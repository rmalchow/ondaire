## Context

Playback nodes are ESP32-S3 boards on 2.4 GHz Wi-Fi, streaming Opus/PCM audio from a Go master over UDP (or TCP as fallback) with a 1 Hz STATUS heartbeat back to the master. The master and web UI already surface per-node clock/servo/underrun telemetry (`NodeRow.svelte`); Wi-Fi-specific weakness (signal, overloaded CPU, low heap) is currently invisible until it manifests as audible drift or silence. Two related mechanisms compound this: the jitter buffer was sized for a 640 ms ceiling while the config already accepts `bufferMs` up to 2000 ms, and the prime (catch-up) burst that re-syncs a rejoining subscriber was only pacing its UDP path — TCP could dump the whole backlog at once and bufferbloat a weak link.

Part of this work is already implemented in the working tree (jitter buffer raised to 128 slots with a 32-slot no-PSRAM fallback; UI slider raised to 2000 ms). This design covers the remaining STATUS-telemetry and prime-pacing work and documents the already-landed buffer sizing for completeness.

## Goals / Non-Goals

**Goals:**
- Give the master (and operator, via the UI) visibility into *why* a Wi-Fi node is struggling: signal strength, memory pressure, CPU saturation, and whether it recently crashed.
- Make the jitter buffer's actual capacity match the `bufferMs` range the config already advertises.
- Make prime catch-up degrade gracefully (fall back to live edge) instead of flooding a weak link, on both transports.
- Keep the wire protocol backward-compatible: old nodes and old masters must keep interoperating.

**Non-Goals:**
- No change to the clock-sync or servo algorithms.
- No Wi-Fi reconnect backoff or roaming logic (tracked separately, see `findings.md` L1).
- No authentication/security hardening of the control plane (out of scope; trusted-LAN posture unchanged).
- No dynamic/adaptive buffer sizing — `bufferMs` remains an explicit per-group config value.

## Decisions

**STATUS v2 as a length-extension, not a new message type.** Appending 5 bytes (RSSI int8, free-heap u16, CPU-idle u8, reset-reason u8) at offset 103 lets `DecodeStatus` treat `StatusLen` (103) as a minimum and read each v2 field only if the payload is long enough. This means an old node talking to a new master, or a new node talking to an old master, both keep working — no version handshake needed. Alternative considered: a new WIRE_TYPE for a "STATUS_EXT" message; rejected as needless complexity for 5 bytes of additive telemetry that's naturally per-STATUS-tick.

**RSSI/heap/CPU-idle/reset-reason as the telemetry set.** These are the four cheapest-to-read signals that directly explain "this node is struggling because of Wi-Fi/resource pressure" rather than a clock-sync problem: `esp_wifi_sta_get_ap_info().rssi`, `esp_get_free_heap_size()`, `ulTaskGetIdleRunTimePercent()` (needs `CONFIG_FREERTOS_GENERATE_RUN_TIME_STATS`, off by default), and `esp_reset_reason()`. All are O(1) reads already exposed by ESP-IDF; no new polling task or timer needed since STATUS already ticks at 1 Hz.

**Zero reads as "unknown", not "bad".** Wired/local (non-ESP32) players never set these fields, and old v1 nodes decode them as zero. The UI only renders the health tiles when at least one of rssi/heap/cpuIdle is nonzero, so a wired player's row doesn't show a false "0 dBm" signal reading.

**Pace TCP prime bursts identically to UDP, at the same `primePace` (~5 ms/frame, ~4x realtime).** Previously TCP wrote the whole catch-up backlog back-to-back under `sub.wmu`, relying on TCP flow control to backpressure — which works, but only after the kernel send buffer and the AP's TX queue are already full, at which point the connection is already bufferbloated. Pacing at the source avoids ever forming that backlog. Alternative considered: leave TCP unpaced and rely on the existing write-deadline abort; rejected because by the time the deadline trips, the link has already absorbed several seconds of backlog that has to drain before live audio resumes.

**Bound catch-up with a realtime-progress check plus a hard round cap (`maxPrimeRounds = 6`).** A subscriber that drains slower than the stream produces can never converge through repeated catch-up rounds; detecting "cumulative elapsed time exceeds cumulative frame-time sent" catches this directly, and the round cap is a backstop against any edge case that check misses (e.g. clock jitter around the boundary). On trip, the subscriber is dropped back into live fan-out and the sink re-anchors over the resulting small gap — the same recovery path already used when a prime round fails outright (`ok == false`).

**Jitter buffer: 128 slots (2560 ms) with PSRAM, 32-slot (640 ms) fallback without PSRAM.** This already shipped in the working tree. 128×3840 B ≈ 480 KB comfortably fits the S3FH4R2's 2 MB PSRAM; a bare no-PSRAM bench board keeps the original 32-slot/640 ms capacity in internal SRAM, since that board is only used for the low-latency wired path where a deep buffer isn't useful anyway.

## Risks / Trade-offs

- [More STATUS bytes on every 1 Hz tick] → negligible: 5 extra bytes at 1 Hz is immaterial next to the audio stream's own bandwidth.
- [`ulTaskGetIdleRunTimePercent()` requires enabling FreeRTOS runtime stats, which adds a small per-context-switch accounting cost] → clocked off the existing `esp_timer`, no new timer/ISR; acceptable given the diagnostic value.
- [TCP prime pacing slows catch-up throughput for genuinely healthy but bursty links] → same pace UDP already uses successfully; a healthy link finishes catch-up in a handful of rounds regardless.
- [Bounding catch-up means a slow-but-recoverable link gets dropped to live instead of eventually catching up] → acceptable: the alternative (unbounded backlog) risks a multi-second RTT and a watchdog reset, which is strictly worse than a brief live-edge gap.
- [128-slot jitter buffer applies even to nodes configured with a small `bufferMs`] → memory cost only (480 KB PSRAM, already available); `find_slot`/`alloc_slot` are linear scans over `s_slots_n`, so no runtime cost scales with unused capacity beyond the scan bound itself, which stays cheap at this size.

## Migration Plan

- Firmware and master can roll out independently and in either order; the length-extension design (see Decisions) guarantees interop during a mixed-version fleet.
- No data migration. `sdkconfig.defaults` change (`CONFIG_FREERTOS_GENERATE_RUN_TIME_STATS`) requires a firmware rebuild+reflash, not just an OTA config push.
- Rollback: revert the firmware or master build independently; both directions degrade gracefully to v1 STATUS behavior (health fields absent/zero).

## Open Questions

- None outstanding — remaining scope is the STATUS v2 telemetry (firmware + master + UI) and TCP prime pacing; the jitter-buffer sizing is already implemented.
