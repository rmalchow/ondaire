## Context

`proposal.md` lays out the two failure paths. This document covers how each one gets fixed and
what was weighed and rejected along the way. The terms *master*, *stream/session*, *generation
(`gen`)*, *pts* and *release loop* are defined at the top of the proposal. Two more are
introduced here:

- **Headroom** is how far ahead of its pts a frame reaches a speaker. It is the release lead
  (`DefaultLeadMs = 50`) plus the speaker buffer (`BufferMs`, default `DefaultBufferMs = 300`),
  so about 350 ms with defaults. Any stall in the release loop that is shorter than the headroom
  is inaudible, provided the loop catches up afterwards. Today it never catches up, which is the
  disk bug.
- **Front-switch** is the queue's way of replacing the current track inside the running session:
  `queueSource.PlayNow` and `PlayUpcoming` set `pendingReopen`, `Next` sets `pendingAdvance`, and
  the next `ReadFrame` closes the old inner source and opens the new one. The generation does not
  change.

Today's release loop (`session.run`, simplified):

```go
tick := time.NewTicker(20 * time.Millisecond)
for {
    <-tick.C
    s.src.ReadFrame(buf)                       // may block: file open, live underflow wait
    pts := s.startMaster.Load() + idx*FrameNanos
    s.srv.ReleaseFrame(pts, payload)
    idx++                                      // counts ticks *received*
}
```

Worked example with defaults: the stream starts at master time `T`, so frame `idx` has
`pts = T + 50ms + idx·20ms`. At `idx = 1000` (20 s in) the user skips to a 90 MB FLAC on an SD
card and the open takes 240 ms. Twelve ticks arrive during the open. The channel keeps one and
drops eleven. When the loop resumes, `idx = 1001` is released at wall time ≈ `T + 20.26 s`, but
its pts is `T + 20.07 s`. It is 190 ms late relative to the 50 ms lead it was meant to have, so it
reaches the speaker with 350 − 240 = 110 ms of headroom instead of 350. Nothing in the loop ever
recovers those 240 ms. A second identical skip leaves −130 ms of headroom, and from then on every
frame arrives after its pts and is dropped. The speakers go silent or stutter until the user
presses Stop and Play, which starts a fresh generation.

Spotify reaches the same failure from the other side. Every `playing` event calls `engine.Play`
(`internal/spotify/manager.go` `onPlay`), and `Play` always replaces the session, so each track
change throws away about 1.35 s of audio that is already in flight.

## Goals / Non-Goals

**Goals:**

- One stream generation from the first song to the last, on the file queue and on Spotify,
  including skips.
- The release loop cannot accumulate lag. It ends up on schedule after any stall.
- Nothing slow (disk open, decoder setup) runs on the release goroutine.

**Non-Goals:**

- **Gapless at the sample level within Spotify.** go-librespot decides what goes into the pipe.
  If it leaves a gap between two tracks, we play that gap as silence. We stop *adding* gaps; we
  cannot remove its gaps.
- **Crossfade.** Not requested, and it would need two decoders mixing at once.
- **Seek and Pause/Resume.** Both bump the generation on purpose (`restartSessionLocked`), so
  speakers drop the old position's audio and the seek or resume is heard immediately. The user
  asks for this jump, and the brief re-prime is the right behaviour for it.
- **Keeping the stream alive after the queue runs out.** When the last queued file ends, the
  session drains and ends as it does today. A later "add to queue" starts a fresh stream. This
  could be revisited separately (a "linger" period of silence).
- **Speaker-side changes.** No ESP32 or player changes, and no wire changes.

## Decisions

### D1. The release loop schedules by the clock and catches up

On each tick the loop computes how many frames are *due* from master time rather than assuming
one:

```go
due := (s.nowMaster() - s.releaseAnchor) / FrameNanos + 1   // frames that should exist by now
for idx < due && released < maxBurst {
    read frame; stamp pts = startMaster + idx*FrameNanos; release; idx++
}
```

`releaseAnchor` is `startMaster - lead`, the master time at which frame 0 is released. It is reset
together with `startMaster` and `anchorSeq` on Resume and Seek, so pause behaves as it does today.
The session needs a `nowMaster func() int64`. The engine already has one (`engine.go`, the test
seam), so it is passed in the same way `now` is.

In the worked example, after the 240 ms open the next tick finds `due ≈ idx + 12`. The loop
releases 12 frames back to back, with correct pts. They are still 190 ms ahead of play-out, so the
speakers play them on time and the stall is inaudible.

**When the loop is further behind than the headroom.** Frames whose pts has already passed (minus
a small margin) are *read and discarded* instead of sent: the speakers would drop them anyway, and
sending them only wastes airtime on Wi-Fi. Reading them keeps the source's position aligned with
the clock. The stream stays in the same generation, and the user hears one short skip instead of
a permanent stutter.

`maxBurst` caps the frames released per tick at the headroom's worth (about 17 frames with
defaults), so one huge stall cannot flood the network in a single tick.

*Alternatives considered:*

- *A ticker that does not drop ticks* (count missed ticks with `time.Since`). This is the same
  idea with more edge cases. The clock is already the authority for pts, so the loop uses it
  directly.
- *Re-anchor with a new generation whenever the loop falls behind.* This turns every slow file
  open into a speaker re-subscribe, which is exactly the dropout we are removing. Rejected.
- *Re-stamp pts from the clock after a stall without catching up* (shift `startMaster` forward).
  This keeps headroom but leaves a gap in pts. Speakers see a hole of N frames and play it as
  silence or treat it as loss, and their sequence and pts continuity checks may complain. Catching
  up is cleaner because the pts stay contiguous.

### D2. Live sources return silence immediately while catching up

`liveReader.ReadFrame` waits up to one frame period (`frameDeadline`) before returning silence.
That wait is right when the loop is on time. During catch-up it would make each owed frame cost
20 ms again, so the loop could never catch up. The fix is a non-blocking path: when the loop owes
more than one frame, it asks the source not to wait. The optional interface is:

```go
type NonBlockingReader interface { ReadFrameNow(dst []byte) error } // silence if nothing buffered
```

The loop uses it for every frame after the first in a burst. Sources that do not implement it
(files) never block on underflow anyway.

*Alternative:* drop the 20 ms wait entirely. Rejected. In steady state the wait is what lets a
live source that is only a few milliseconds late deliver real audio instead of a silence frame.

### D3. The queue opens the next item on a preparer goroutine

`queueSource` gets a single background *preparer*. Whenever it knows which item comes next
(after `prime`, after each advance, and on `Append` when nothing is prepared), the preparer opens
that item **without holding `q.mu`** and stores the result in `q.prepared`
(`{index, uri, src}`). At the boundary, `ReadFrame` swaps in `q.prepared` instead of calling
`open`:

- **End of track:** the inner source returns EOF, `prepared` matches `cur+1`, and the swap takes
  microseconds. If the preparer has not finished yet (a very short track, or a very slow disk),
  `ReadFrame` returns silence for that frame and tries again on the next one. It never waits.
- **Skip (`Next`) / promote (`PlayUpcoming`) / play-now (`PlayNow`):** the mutator records the
  *target* and asks the preparer for it. `ReadFrame` keeps playing the **current** track until the
  target is ready, then swaps. Playing a little more of the old song is far better than releasing
  silence or stalling. If the target equals the already-prepared next item (the usual "skip"),
  the swap is immediate.
- **A failed open** marks the item unplayable. The preparer moves on to the next item, matching
  today's skip-unplayable behaviour in `openCurrentLocked`.
- **Stale results:** every request carries the queue's `rev`. A preparer result whose `rev` or
  `uri` no longer matches (the user removed or reordered the item meanwhile) is closed and
  discarded.

Worked example, queue `[a.flac, b.flac, c.flac]` while `a` is playing:

| moment | `cur` | `prepared` | release loop |
|---|---|---|---|
| `a` starts | 0 | (preparer opening `b`) | frames of `a` |
| preparer done | 0 | `b` open | frames of `a` |
| user skips | 0 | `b` open, target = 1 | next `ReadFrame` swaps: frames of `b` |
| after swap | 1 | (preparer opening `c`) | frames of `b` |
| user promotes `c` while `c` still opening | 1 | target = 2, pending | frames of `b` until `c` ready, then `c` |

`Close` stops the preparer and closes any prepared source, so a session that ends leaves no open
file handles.

*As implemented:* every move to another track is a single operation. The target is placed at
`cur+1` and `switchPending` is set: `Next` changes nothing in the list, `PlayNow` inserts the
item, `PlayUpcoming` moves the item there, and end of track behaves like `Next`. The preparer
therefore only ever opens `items[cur+1]`. Prepared results are keyed by URI rather than by `rev`:
when the next item changes, the mismatched result is closed and the new next item is opened. An
item that cannot be opened is removed from the list. The preparer runs inline unless `async()`
is called. The engine calls it; the existing synchronous unit tests do not, so they stay
deterministic.

*Alternatives considered:*

- *Open the next file synchronously, but earlier* (for example 2 s before the end, inside
  `ReadFrame`). This still blocks the release loop, only at a different moment. Rejected.
- *Open in the mutator (`Next`) under the engine lock.* That moves the stall onto the API request
  and holds `e.mu`, which the heartbeat and other requests need. Rejected.
- *Only fix the clock (D1) and leave the open on the release loop.* Catch-up hides stalls shorter
  than the headroom, but a slow network share can exceed 350 ms. D1 is the safety net and D3
  removes the cause. Both are wanted.

### D4. `Engine.Ensure(uri)`: start unless already streaming

```go
// Ensure starts uri unless it is already the running, un-paused session's URI.
func (e *Engine) Ensure(uri string) error
```

Under `e.mu`: if `e.sess != nil && e.sess.uri == uri && !e.sess.paused.Load()`, return nil.
Otherwise, behave exactly like `Play(uri)`. A paused session still restarts, which matches today's
behaviour.

The Spotify manager calls `Ensure` where it called `Play`. `Play` keeps its "always replace"
meaning because the REST `/play` handler relies on it: clicking a radio station that has stalled
reconnects it.

*Alternative:* make `Play` itself idempotent for live sources. Rejected. Re-clicking a radio
station is a legitimate "reconnect", and a hidden no-op would make it look broken. Making it a
separate method keeps the user path and the automation path visibly different.

*Alternative:* track "already streaming" inside the Spotify manager with a flag. Rejected. The
flag goes stale whenever something else ends the session (the user plays a file, the engine fails
over, the master changes), and the engine is the only party that knows what is actually running.

### D5. Spotify manager: same-endpoint `playing` is a refresh, and stop is debounced

`onPlay(eid)`:

- **Same endpoint already active** (`hasActive && active == eid`): skip regrouping, call
  `engine.Ensure("spotify:"+eid)` (a no-op while the stream runs, and a restart if something else
  stopped it), then `RefreshPlayback`. Regrouping is skipped on purpose. It runs once when the
  endpoint starts, so speakers the user added or removed by hand during the session are not pulled
  back on every track. Preset player-set edits therefore take effect on the next *fresh* start of
  that endpoint. Today's comment says "applies on the next play", and this makes that precise.
- **Different endpoint, or none active:** unchanged clean handoff (Stop, regroup, Play).

`onStop(eid)`:

- If `eid` is the active endpoint, start a **grace timer** (3 s) instead of calling `engine.Stop`
  right away, and keep `hasActive`. During those 3 s go-librespot writes nothing, so the live
  source releases silence. A real pause on the phone is therefore silent at once; only the
  teardown is delayed.
- `onPlay` on the same endpoint cancels the timer, and the stream simply continues.
- When the timer fires and `active == eid` still holds, clear `hasActive` and call `engine.Stop()`,
  exactly as today.
- `Deactivate` cancels the timer, since the user's own action wins. Because the generation-guard
  check runs under `m.mu`, a timer that fires concurrently sees `hasActive == false` and does
  nothing.

Each timer is tagged with a sequence number so that an old timer firing after a newer stop/play
cycle is ignored.

Why 3 s: a stop/play pair around a skip arrives within milliseconds. Users pausing and resuming
within 3 s ("wait, what did they say?") also keep the stream, which is a bonus. Anything longer
keeps the group "playing" silence for too long. It is a constant, not a setting, until someone
needs to change it.

*Alternative:* map Spotify pause/resume onto `Engine.Pause/Resume`. Rejected for this change.
Resume bumps the generation (D39) and gives no continuity benefit, while it adds a third state
that `Deactivate`, the UI and the phone would all have to agree on.

## Risks / Trade-offs

- **[Risk] go-librespot's exact event sequence on a track change is unverified.** The code
  comments say 0.7.3 puts track info on `playing` and that newer versions add `metadata`.
  Whether `paused`/`not_playing` appears between tracks is unknown. → D4 and D5 are correct
  whatever the sequence is, because a repeated `playing` is a no-op and a short stop is absorbed.
  Task 1.1 still captures a real sequence from the bridge's Info logs (`spotify playing` /
  `spotify stop`) before and after the change, so we know the cause is the one we fixed.
- **[Risk] Catch-up bursts on Wi-Fi.** Releasing about 12 frames at once after a stall is a short
  traffic spike. → `maxBurst` caps it at one headroom's worth. With D3, file stalls become rare,
  so bursts are rare.
- **[Risk] The preparer opens files the user will never hear** (it opens `b`, then the user clears
  the queue). → At most one prepared source exists at a time. It is closed on any mismatch and on
  `Close`. Opening costs one file handle and one decoder.
- **[Trade-off] A skip may play up to one file-open time more of the old song.** This happens only
  when the target was not pre-opened (a promote far down the list). It is preferable to silence.
- **[Trade-off] A Spotify pause takes 3 s to show as "idle"** in the UI and on the controller's
  other views. The audio itself is silent at once.
- **[Risk] Re-reading the clock every tick changes pacing in the steady state.** → In the steady
  state `due == idx + 1` every tick, so the behaviour is identical to today. A unit test pins it:
  a fake clock that advances exactly 20 ms per tick must release exactly one frame per tick.

## Migration Plan

This is a pure behaviour change on the master, with nothing persisted and no protocol change.
Roll out with a normal release. Rollback means reverting the commit. Mixed fleets are unaffected
because speakers see an ordinary, longer-lived stream.

## Open Questions

- Should the grace period (3 s) be exposed as a config knob? Proposed answer: no, not until a real
  need appears.
- Should the queue linger for a few seconds after its last item, so that "add to queue right after
  it ran out" continues the same stream? This is out of scope here and noted under Non-Goals.
