## 1. ESP32 firmware: health telemetry

- [x] 1.1 Add `netif_rssi()` wrapper over `esp_wifi_sta_get_ap_info()` (`netif.c`/`netif.h`)
- [x] 1.2 Enable `CONFIG_FREERTOS_GENERATE_RUN_TIME_STATS` / `CONFIG_FREERTOS_USE_TRACE_FACILITY` (`sdkconfig.defaults`)
- [x] 1.3 Gather RSSI, free heap, CPU idle %, reset reason in `status_build()` (`status.c`)
- [x] 1.4 Extend `wire_status_t` / `WIRE_STATUS_LEN` to v2 (108 bytes) and encode the new fields (`wire.c`/`wire.h`)
- [ ] 1.5 Flash to a real board and confirm STATUS still parses at the master with the new fields populated (RSSI non-zero while associated, reset reason correct after a forced watchdog reset)

## 2. ESP32 firmware: jitter buffer capacity

- [x] 2.1 Raise `JITTER_SLOTS` to 128 (2560 ms) with PSRAM, `JITTER_SLOTS_MIN` 32-slot fallback without PSRAM (`player.c`)
- [ ] 2.2 Verify actual PSRAM allocation succeeds and fallback path triggers correctly on a no-PSRAM bench board

## 3. Go master: STATUS v2 wire decode/encode

- [x] 3.1 Add `StatusLenV2` and v2 fields to `StatusPayload`, backward-compatible `AppendTo`/`DecodeStatus` (`internal/stream/control.go`)
- [x] 3.2 Round-trip test for v2 payload and backward-compat test for v1-truncated payload (`internal/stream/control_test.go`)
- [x] 3.3 Thread telemetry fields through `PlaybackStat` (`internal/api/deps.go`) and `runCombined` (`cmd/ondaire/main.go`)
- [ ] 3.4 Run `go test ./internal/stream/... ./internal/api/...` and confirm green

## 4. Go master: prime catch-up pacing

- [x] 4.1 Rename `primePaceUDP` to `primePace`, apply the same pacing to `primeTCP` (`internal/source/prime.go`)
- [x] 4.2 Add `maxPrimeRounds` backstop and a realtime-progress check that abandons catch-up to the live edge (`internal/source/prime.go`)
- [ ] 4.3 Add/extend a test exercising the abandon-to-live-edge path (slow subscriber simulation) — not yet covered by existing prime tests
- [ ] 4.4 Run `go test ./internal/source/...` and confirm green

## 5. Web UI

- [x] 5.1 Add `rssiDbm`/`freeHeapKb`/`cpuIdlePct` gauges (`web/src/lib/stats.svelte.js`)
- [x] 5.2 Add Wi-Fi health tiles + crash-reset tile to `NodeRow.svelte`, gated on nonzero telemetry so wired players don't show them
- [x] 5.3 Raise the buffer-ms slider max from 500 to 2000 (`GroupCard.svelte`)
- [ ] 5.4 Manually verify in the browser: a Wi-Fi node shows signal/heap/cpu tiles, a wired/local player does not, and the buffer slider allows up to 2000 ms

## 6. Wrap-up

- [ ] 6.1 Update any protocol/wire documentation (e.g. §6.3 STATUS reference) to describe the v2 layout and the min-length compat rule
- [ ] 6.2 Run full `go build ./...` and the ESP32 firmware build to confirm no compile regressions
- [ ] 6.3 Run `openspec-sync-specs` to promote these delta specs into `openspec/specs/` once verified
