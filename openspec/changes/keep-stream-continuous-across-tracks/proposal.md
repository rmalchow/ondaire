## Why

Moving from one song to the next — on its own at the end of a track, or because the user
skipped — should sound like a DJ crossing from one record to the next: the speakers keep
playing and the next song simply starts. Today it doesn't, on both of the sources that have
"songs":

- **Spotify:** the end of every song is cut off and the next one starts after a dropout.
- **Files from disk (the play queue):** skipping, and to a lesser degree the automatic move to
  the next file, can stutter or drop out, and the problem gets worse the more often you skip.

The two have different causes, but they break the same promise, so this change fixes both and
writes the promise down once.

### Vocabulary used below

- **Master** — the ondaire node that owns a group of speakers and produces its audio.
- **Stream / session** — the one continuous flow of 20 ms audio frames the master sends to all
  speakers in its group. In code it is the `session` struct in `internal/group/session.go`,
  started by `Engine.installSession` in `internal/group/play.go`.
- **Generation (`gen`)** — the number that identifies a stream. When it changes, every speaker
  throws away whatever audio it has buffered, re-subscribes, and waits for a new start time.
  That is right when the user picks a different source; it is wrong between two songs of the
  same source.
- **pts (presentation timestamp)** — the moment, on the shared master clock, at which a frame
  must come out of every speaker. Speakers hold a frame until its pts; a frame that arrives after
  its pts is too late and is dropped.
- **Release loop** — `session.run()`: a 20 ms ticker that reads one frame from the source, stamps
  its pts and hands it to the network (`ReleaseFrame`).

### Spotify: every track change restarts the stream

What happens today when Spotify song A ends and song B begins:

1. go-librespot (the Spotify Connect program ondaire runs, see `internal/spotify/bridge.go`)
   starts writing song B's audio into the pipe ondaire reads from.
2. It sends a `playing` event carrying song B's title over its event socket.
3. `Bridge.handleEvent` passes that to `Manager.onPlay` (`internal/spotify/manager.go`), which
   calls `engine.Play("spotify:")` — the same call it makes when Spotify is first switched on.
4. `Engine.Play` → `installSession` stops the running session and starts a new one, `gen + 1`.
5. Everything still on its way from song A is thrown away: up to 1 s in the Spotify source's
   read-ahead buffer (`readaheadFrames = 50` × 20 ms in `internal/audio/live.go`), the 50 ms
   release lead and the speakers' own buffer (`BufferMs`). **That is the cut-off ending.**
6. Speakers re-subscribe to the new generation and only make sound once the new start time
   arrives. **That is the dropout before song B.**

### Disk: a slow file open makes the stream permanently late

The file queue (`queueSource` in `internal/group/queuesource.go`) already keeps one generation
across songs and across skips — that part is right. The problem is timing:

1. When a song ends, or the user presses skip (`Engine.Next`, `PlayQueuedNow`, or playing a
   file while the queue runs), the queue opens the next file **inside `ReadFrame`, on the
   release loop's own goroutine**. Opening means reading the file header, building a decoder and
   possibly a resampler — for a large FLAC on an SD card or a network share this can take tens to
   hundreds of milliseconds.
2. While that happens the 20 ms ticker keeps firing, but Go's `time.Ticker` keeps only one
   pending tick and **drops the rest**.
3. The pts of each frame is `startMaster + idx × 20 ms`, where `idx` counts frames released — it
   counts ticks that were *received*, not time that *passed*. After a 200 ms stall, ten ticks
   were dropped, `idx` is ten frames behind the clock, and every frame from then on is released
   200 ms later relative to its pts than before.
4. Speakers have only the lead (50 ms) plus their buffer of headroom. One stall eats part of it;
   the stream never catches up; a few skips later frames arrive after their pts and are dropped.
   **That is the stutter, and why it gets worse with every skip.**

The same drift affects Spotify between tracks today: when go-librespot pauses briefly to load the
next song, the source waits up to one frame period before returning silence, the release loop
overruns its tick, and ticks are dropped in the same way.

## What Changes

- **A track change never starts a new stream.** Spotify's `playing` event for the endpoint that is
  already streaming refreshes metadata and position; it does not call `Play`. The engine gains an
  "ensure playing" entry point that starts a source only if that exact source is not already the
  running, un-paused session. `Play` keeps its "always replace" meaning for user actions.
- **A brief Spotify stop/start is absorbed.** A `paused`/`stopped` event followed within a short
  grace period by `playing` on the same endpoint keeps the stream. During the grace period the
  stream carries silence, so a real pause on the phone still sounds instant.
- **The release loop keeps time by the clock, not by counting ticks.** After any stall it
  releases the frames it owes so the stream ends up exactly where the clock says it should be;
  a stall can never leave a permanent lag.
- **The next file is opened off the release loop.** The queue opens the next item ahead of the
  end of the current one, and a skip opens its target before swapping it in, so the release
  loop never waits for a disk.
- **Unchanged:** user-initiated source changes, Stop, switching between Spotify endpoints, Seek,
  Pause/Resume, and pausing Spotify for longer than the grace period still start a new generation
  exactly as today.

No API, wire-protocol or configuration changes. No **BREAKING** changes.

## Capabilities

### New Capabilities

- `stream-continuity`: when the master may and may not start a new stream generation, and the
  timing guarantee that the stream stays on schedule across track boundaries, skips and source
  stalls — for the file queue and for Spotify.

### Modified Capabilities

<!-- openspec/specs/ is empty — there are no existing capability specs to modify. -->

## Impact

- `internal/group/session.go` — release loop schedules by elapsed master-clock time and catches
  up after a stall.
- `internal/group/queuesource.go` — the next/skip target is opened off the release goroutine and
  swapped in ready.
- `internal/group/play.go` — new `Engine.Ensure(uri)` next to `Play`; `Next`/`PlayQueuedNow`/
  `playFile` front-switch hand the open to the queue's preparer.
- `internal/audio/live.go` — a non-blocking frame read for catch-up (silence instead of a 20 ms
  wait when the loop is behind).
- `internal/spotify/manager.go` — `onPlay` uses `Ensure` for an already-active endpoint;
  `onStop` is debounced; `Deactivate` cancels a pending stop. The package's `Engine` interface
  gains `Ensure` (`*group.Engine` is passed straight in from `cmd/ondaire/main.go`, so no adapter
  change).
- Tests in `internal/group` and `internal/spotify`.
- No change to speakers (ESP32 or Linux players), the wire protocol, the web UI or the REST API.
