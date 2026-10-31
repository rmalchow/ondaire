## 1. Baseline evidence

- [ ] 1.1 Capture a Spotify track-change sequence from the master's logs (`spotify playing` / `spotify stop` / `playback started gen=`) and confirm each track change logs a new `gen`; record the event order in this change
- [x] 1.2 Write a failing test in `internal/group` that drives a session with a fake master clock and a queue whose next item's open sleeps 240 ms, skips twice, and asserts frames are released with full lead (pts − release time ≈ lead) afterwards — demonstrates the accumulated lag

## 2. Release loop keeps time by the clock (D1, D2)

- [x] 2.1 Pass `nowMaster` into `session`; add `releaseAnchor` reset alongside `startMaster`/`anchorSeq` in `installSession` and `restartSessionLocked`
- [x] 2.2 Rewrite `session.run` to release every due frame per tick (capped at `maxBurst` = headroom frames), reading-and-discarding frames whose pts has already passed
- [x] 2.3 Add optional `ReadFrameNow` (non-blocking, silence on empty) to `liveReader` and use it for every frame after the first in a catch-up burst
- [x] 2.4 Tests: steady state releases exactly one frame per 20 ms tick; a 240 ms stall is followed by a 12-frame burst with contiguous pts; a stall beyond headroom discards late frames and keeps `gen`; pause/resume and seek still reset the schedule
- [x] 2.5 Test 1.2 passes

## 3. Queue opens the next item off the release loop (D3)

- [x] 3.1 Add a preparer goroutine to `queueSource` that opens the requested item without holding `q.mu` and stores `{index, uri, rev, src}` in `q.prepared`; discard and close stale results
- [x] 3.2 Request preparation of `cur+1` after `prime`, after each advance, and on `Append` when nothing is prepared
- [x] 3.3 End of track: swap in the prepared source; if not ready, return silence for that frame (never block)
- [x] 3.4 `Next` / `PlayUpcoming` / `PlayNow`: record the target, keep playing the current item until the target is prepared, then swap; immediate when the target is already prepared
- [x] 3.5 Unplayable item: preparer marks it and moves on to the next item, same as `openCurrentLocked` today
- [x] 3.6 `Close` stops the preparer and closes any prepared source; verify no file handle leaks in tests
- [x] 3.7 Tests: slow open never blocks `ReadFrame` (> one frame period); skip to prepared item is immediate; promote to unprepared item keeps the current track until ready; reorder/remove during preparation discards the stale result; gen unchanged across all of these
- [x] 3.8 Run existing `queuesource_test.go` / `play_test.go` unchanged and green

## 4. Engine.Ensure (D4)

- [x] 4.1 Add `Engine.Ensure(uri)` in `internal/group/play.go`: no-op when the running, un-paused session has that uri, else `Play(uri)`
- [x] 4.2 Tests: same uri running → no new gen; paused → restarts; different uri → replaces; idle → starts

## 5. Spotify manager continuity (D5)

- [x] 5.1 Add `Ensure` to the `spotify.Engine` interface and the `fakeEngine` in `manager_test.go`
- [x] 5.2 `onPlay`: same active endpoint → no regroup, `Ensure` + `RefreshPlayback`; different/none → existing clean handoff
- [x] 5.3 `onStop`: start a 3 s sequence-tagged grace timer instead of stopping; timer fires → clear `hasActive` and `engine.Stop()` if still the active endpoint
- [x] 5.4 `onPlay` on the same endpoint and `Deactivate` cancel the pending timer; `Close` cancels all timers
- [x] 5.5 Tests (injectable timer/clock): repeated `playing` on the same endpoint → one `Play`, no `Stop`; `paused`→`playing` within grace → no `Stop`; `paused` alone → `Stop` after grace; `Deactivate` during grace → no `Stop`; endpoint switch → unchanged handoff (existing `TestSwitchEndpointCleanHandoff` still green); update `TestOnPlayPresetRegroupsAndPlays` for no-regroup-on-repeat

## 6. Verification

- [x] 6.1 `go test -race ./internal/group/... ./internal/spotify/... ./internal/audio/...` green (compare any unrelated race failures against base)
- [ ] 6.2 Bench check on real hardware: play a Spotify playlist across ≥ 5 track changes and skips — log shows one `playback started` gen for the whole run, track endings audible to the end
- [ ] 6.3 Bench check: file queue of ≥ 5 large FLACs, skip repeatedly ≥ 10 times — no stutter, single gen in logs
- [ ] 6.4 Bench check: pause on the phone → speakers silent immediately, group idle after ~3 s; resume within 3 s → same gen
