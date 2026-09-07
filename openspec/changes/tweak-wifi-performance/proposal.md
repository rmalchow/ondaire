## Why

ESP32 playback nodes on Wi-Fi are currently a black box from the master's perspective: a node can be starved by a weak signal, a pegged CPU, or a low-heap condition, and the only visible symptom is silence or drift — there's no telemetry to tell an operator *why*. Separately, the jitter buffer (32 slots / 640 ms) is smaller than the config already allows (`bufferMs` up to 2000 ms per `findings.md` M1), so a deliberately large buffer silently degrades into a drop/re-anchor loop instead of absorbing the jitter it was configured for. And the prime (catch-up) burst that re-syncs a rejoining subscriber sends UDP paced but TCP unpaced and unbounded, which can bufferbloat a weak Wi-Fi link into a multi-second RTT and a watchdog reset instead of gracefully falling back to the live edge.

## What Changes

- Add v2 STATUS health telemetry from ESP32 nodes: connected-STA RSSI, free heap headroom, FreeRTOS CPU idle %, and last reset reason — wire-compatible extension (108 bytes, old 103-byte STATUS still decodes).
- Surface the new telemetry in the web UI (`NodeRow`) as additional health tiles (signal, heap, cpu idle, last-reset-reason when crash-like), following the existing rolling-average/sparkline pattern.
- Raise the ESP32 jitter buffer from 32 to 128 slots (640 ms → 2560 ms) so it can actually hold the `bufferMs` range the config already advertises (up to 2000 ms), with a smaller 32-slot fallback on no-PSRAM bench boards.
- Raise the web UI's buffer-ms slider max from 500 to 2000 ms to match.
- Pace the TCP prime burst at the same ~4x-realtime rate as UDP (previously unpaced/back-to-back), and bound catch-up to a small number of rounds with a realtime-progress check, so a subscriber that can't keep up is dropped back to the live edge instead of being flooded.
- Add cheap CPU idle-time instrumentation (`CONFIG_FREERTOS_GENERATE_RUN_TIME_STATS`) to compute the CPU idle % telemetry.

## Capabilities

### New Capabilities
- `node-health-telemetry`: ESP32 nodes report RSSI/heap/CPU-idle/reset-reason to the master over STATUS; the master and UI surface it for diagnosing weak/overloaded nodes.
- `stream-prime-pacing`: prime (catch-up) bursts are paced and bounded on both UDP and TCP, so a subscriber that can't keep up is dropped back to the live edge instead of flooding a weak link.
- `playback-buffering`: jitter buffer capacity and the configurable `bufferMs` range are made consistent (both support up to ~2000 ms) instead of the buffer silently capping out at 640 ms.

### Modified Capabilities
(none — no prior specs exist for these areas yet)

## Impact

- ESP32 firmware: `netif.c/h` (RSSI read), `status.c` (telemetry gather), `wire.c/h` (STATUS v2 encode), `player.c` (jitter buffer size), `sdkconfig.defaults` (runtime stats config).
- Go master: `internal/stream/control.go` (STATUS v2 decode/encode + test), `internal/source/prime.go` (TCP pacing + bounded catch-up), `internal/api/deps.go` (`PlaybackStat` fields), `cmd/ondaire/main.go` (wiring telemetry into API response).
- Web UI: `web/src/lib/stats.svelte.js` (new gauges), `web/src/components/NodeRow.svelte` (health tiles), `web/src/components/GroupCard.svelte` (buffer slider range).
- Wire protocol: STATUS payload version bump (backward compatible, additive only).
