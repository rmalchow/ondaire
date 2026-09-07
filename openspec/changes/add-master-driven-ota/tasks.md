## 1. Baseline verification

- [ ] 1.1 Confirm the `STATUS` v2 108-byte layout is present and consistent in both `esp32/main/wire.h` (`WIRE_STATUS_LEN`) and `internal/stream/control.go` (`StatusLenV2`); the v3 fields append at offset 108 and must not be written against a tree where `tweak-wifi-performance` was reverted or renumbered
- [ ] 1.2 Add the missing `WIRE_SETCHAN` (`0x36`) constant to `esp32/main/wire.h` so the packet-type tables in `wire.h` and `internal/stream/wire.go` match again (pre-existing drift; this change no longer adds a packet type of its own)
- [ ] 1.3 Confirm `add-node-management-api` has landed — this change's update trigger is an authenticated endpoint on the node's management server, and there is nothing to call without it
- [ ] 1.4 Build a bench board with `./build.sh esp32s3` via the Docker IDF path and confirm it boots, joins Wi-Fi and is discovered — the known-good starting point every later step is compared against

## 2. Firmware identity (independently shippable)

- [x] 2.1 Add a `BOARD_PROFILE` define to every `esp32/boards/board_*.h`, set to the build-system board id (`esp32s3-amped`, `esp32s3-hifi-plus`, …), distinct from the existing human-facing `BOARD_NAME`
- [x] 2.2 Advertise `ver` (from `esp_app_get_description()->version`) and `board` (from `BOARD_PROFILE`) as mDNS TXT keys in `esp32/main/mdns_adv.c`
- [x] 2.3 Add `Board` to `discovery.Peer` and parse the `board` TXT key in `internal/discovery/parse.go`; confirm `AppVersion` now populates for ESP32 nodes, which previously left it empty (the `ota` key is parsed in 6.4, alongside the eligibility gate it feeds — it must not exist before 5.9 makes it true)
- [x] 2.4 Surface version and board through `cluster.NodeRecord` → `contracts.NodeInfo` → `GET /api/cluster`, and add discovery tests for a node advertising both keys and one advertising neither (must stay fully usable, identity reported unknown)
- [x] 2.5 Show the running firmware version and the board profile on the node row in `web/src/components/NodeRow.svelte`
- [x] 2.6 Flash the bench board and verify the master reports its version and board; verify a node built for a different profile reports a different `board` — done on an esp32s3-amped-plus: mDNS carries `ver=v0.40.1-1-g12f4de63 board=esp32s3-amped-plus` and the masters (v0.41.0) report both, while the two older speakers on the same LAN report neither and stay usable

## 3. Master-side firmware catalog, cache and upload

- [x] 3.1 Create `internal/firmware/` with a catalog client that fetches and parses the published JSON index over HTTPS with certificate validation, keyed by board profile
- [x] 3.2 Make the catalog URL a configurable master setting defaulting to the `ondaire.net` catalog — never a hard-coded origin (design D1: a site outage, a fork, or an air-gapped install must be a config change, not a dead fleet)
- [x] 3.3 Implement the image cache: download on demand, verify SHA-256 against the catalog entry before retaining, and serve subsequent requests from the cache so one download serves a whole fleet of same-board speakers
- [x] 3.4 Handle catalog failure without losing capability: an unreachable or malformed catalog leaves cached images installable and retains the previous view rather than discarding it
- [x] 3.5 Read the authoritative version from each image's embedded `esp_app_desc_t`, not from the filename or the catalog entry, and surface a disagreement rather than propagating it
- [x] 3.6 Implement operator upload of a custom image, recording provenance so an uploaded image is never reported as a catalog release
- [x] 3.7 **Exempt the upload route from the global body limit.** `internal/api/api.go:88` applies `bodyLimitMiddleware(1 << 20)` ("§9 no large uploads") to everything, and a firmware image is ~1 MB — right on the boundary, so upload will fail, increasingly often as images grow
- [x] 3.8 Unit-test the store against a real CI artifact (`fw/ondaire-app-<board>.bin`), a truncated file, a garbage file, a malformed catalog, and a catalog entry whose digest does not match the file it points at
- [x] 3.9 Add the `GET /firmware/<board>/<version>.bin` route to `internal/api/api.go`, registered before the SPA catch-all (`e.GET("/*", s.handleSPA)`) so it is not swallowed by it; 404 on unknown board or version
- [x] 3.10 Add `GET /api/firmware` listing what is cached, what the catalog offers, and what was uploaded — with provenance
- [x] 3.11 Add `POST /api/firmware/upload`
- [ ] 3.12 Publish the catalog JSON from `site/`, generated at release time, with image URLs pointing at the **GitLab release assets** (`firmware-release` already publishes them with `expire_in: never`) rather than at files staged into the site image — the site image is rebuilt per release and carries only that release's firmware, so a site-hosted catalog could never list more than one version (design D1a)
- [ ] 3.13 Implement the retention policy in the index generator: at minimum the last few minor releases plus every patch of the current minor, per board
- [ ] 3.14 Add a test asserting the generated index lists more than one version per board — retention lives in a generation step and would otherwise erode silently back to "newest only" (design Risks)
- [x] 3.15 Support installing an older available version, not only the newest, so a bad release is recoverable without a USB visit to every speaker
- [ ] 3.16 Never evict a cached image whose version any known node is currently running — it is the downgrade target (design open question 6)
- [ ] 3.17 Document the retention policy and the release flow in `RELEASING.md`
- [x] 3.18 Verify by `curl`ing the node-facing route and checking the received bytes' SHA-256 against what `GET /api/firmware` reported — verified: uploaded an image, read its digest from `GET /api/firmware`, fetched it back from the node-facing route and compared — MATCH, with the digest also returned as a response header

## 4. Wire protocol: STATUS v3 only

- [x] 4.1 Extend `StatusPayload` with the update phase byte and progress byte at offset 108 (`StatusLenV3 = 110`) in `internal/stream/control.go`, keeping the minimum-length decode rule so an older 103- or 108-byte payload still decodes
- [x] 4.2 Mirror it in `esp32/main/wire.h` / `wire.c`: `WIRE_STATUS_LEN` 108 → 110 plus the two new `wire_status_t` fields
- [x] 4.3 Add round-trip codec tests on both sides, including the cross-version cases from the spec: new master decoding an old node's shorter STATUS, and old master decoding the longer one
- [ ] 4.4 Update `docs/developer/player-protocol.md` §6 with the STATUS v3 layout. **No new control-plane packet type** — the update order rides the node's authenticated HTTP management API (design D2)

## 5. Firmware OTA path

- [x] 5.1 Add `esp_http_client` to `esp32/main/CMakeLists.txt` (alongside the already-declared, currently-unused `app_update`)
- [x] 5.2 Enable `CONFIG_BOOTLOADER_APP_ROLLBACK_ENABLE` in `esp32/sdkconfig.defaults` and confirm every board still builds and fits its OTA slot
- [x] 5.3 Write `esp32/main/ota.c` / `ota.h`: an update state machine on a dedicated task at priority 4 (below `ctrl_rx` 19 and `ctrl_st` 9), with the phases idle / downloading / verifying / pending-reboot / failed and the failure reasons wrong-board, bad-digest, http-failed, no-space, playing
- [x] 5.4 Implement the pre-transfer guards, in order and before any HTTP connection is opened: board-profile `strcmp` against `BOARD_PROFILE`; digest equal to the running firmware (no-op); already downloading this digest (no-op); player currently `PLAYING` (reject with reason)
- [x] 5.5 Stream the body into the inactive partition via `esp_ota_begin`/`write`/`end`, hashing as it goes, in paced chunks with a yield between them (design D6 — an unpaced bulk transfer bufferbloats the link, the same failure `tweak-wifi-performance` paces the TCP prime burst to avoid)
- [x] 5.6 Verify SHA-256 and byte count, and let ESP-IDF's own descriptor check reject a wrong chip target, before calling `esp_ota_set_boot_partition`; on any failure leave the boot partition untouched
- [x] 5.7 Implement the deferred reboot: reboot immediately if idle, otherwise hold in pending-reboot until playback stops or a bounded wait elapses
- [ ] 5.8 Expose the state machine's entry point to the management server's `POST /api/update` handler (`add-node-management-api` task 5.1), and add the phase/progress fields to `esp32/main/status.c`'s `status_build()`
- [x] 5.9 Advertise `ota=1` in `esp32/main/mdns_adv.c` — added in THIS section, not with `ver`/`board` in §2, because the key is a promise that the node will honour an update order and must not be true before 5.3-5.8 land (design D9a)
- [ ] 5.10 Implement the rollback gate in `esp32/main/app_main.c`: call `esp_ota_mark_app_valid_cancel_rollback()` only after `services_task` has an IP *and* `mdns_adv_start()` succeeded — not at `app_main` entry (design D7: a bad `netif.c` change must be recoverable, which is the exact class of change that motivated this feature)

## 6. Master-side dispatch

- [x] 6.1 Trigger updates through the authenticated management client from `add-node-management-api` task 6.2 — no changes to `internal/playback/remote.go` or `driver.go`, which stay purely soft-state
- [x] 6.2 Handle the node's immediate response: accepted, refused-because-playing, refused-because-wrong-board, unauthenticated, and unreachable, each distinguishable to the operator
- [x] 6.3 Decode the STATUS v3 update phase/progress into `PlaybackStat` (`internal/api/deps.go`) and expose them via `GET /api/playback/statuses`
- [x] 6.4 Gate eligibility on the declared capability: a node without `ota=1` is reported as not updatable (a third state beside up-to-date and out-of-date), the UI offers no update for it, and `POST /api/playback/update` rejects it before any order is built
- [x] 6.5 Add `POST /api/playback/update` taking exactly one node — there is no fleet update, by decision (design open question 2), so no sequencing machinery is needed

## 7. Bench validation gate — before any installed speaker is targeted

- [x] 7.1 On a USB-attached bench board, perform a successful end-to-end OTA and confirm the new version is advertised and the image is marked valid — passed: installed to the inactive slot, rebooted into it, advertised the new version, and logged "new firmware confirmed healthy; rollback cancelled"
- [x] 7.2 Exercise the wrong-board rejection with an image built for a different profile; confirm no bytes are written and the reason is reported — passed: refused with reason=1 before opening the URL
- [x] 7.3 Exercise the digest rejection with a deliberately corrupted image; confirm the running firmware is untouched — passed: downloaded, digest rejected (reason=2), boot partition untouched, node still on the previous firmware
- [x] 7.4 Exercise the playing rejection while the board is streaming, and the deferred reboot by starting playback mid-download — passed both halves: refused with reason=5 while audio was flowing; and an update ordered while silent completed its download after playback started, held in pending-reboot, and rebooted the moment playback stopped
- [x] 7.5 **Prove the rollback fires**: build an image with deliberately broken Wi-Fi credentials handling, OTA it, and confirm the board returns on its previous version with no USB intervention (design D7 — untested rollback is not a safety net) — passed: an image with deliberately broken Wi-Fi installed, booted, failed to associate for 30 s, rebooted itself, and the bootloader brought back the previous version, which rejoined and served its API again. Found TWO defects doing it — see the fix commit
- [x] 7.6 Confirm audio quality is unaffected by a download running against a live stream — no dropouts: with a transfer running against a live stream the node reported silence=0, synced, buffered 21 frames, cpu idle 80%

## 8. Operator surface and docs

- [x] 8.1 Add the firmware row to `web/src/components/NodeRow.svelte`: running version, update-available affordance, progress while updating, and the distinct states for rejected-because-playing, pending-reboot, failed-with-reason, and rolled-back
- [x] 8.2 Plumb the new fields through `web/src/lib/stats.svelte.js` following the existing telemetry pattern — needed no change: the poller stores each status object whole (`m[s.nodeId] = s`), so the new fields arrive with it. The per-metric lists there are for the charted gauges and counters, which these are not
- [x] 8.3 Ensure "no image for this board" is visually distinct from "up to date"
- [x] 8.4 Add the custom-upload affordance, show image provenance (catalog release vs operator upload) wherever versions are offered, and let the operator pick an older version rather than only the newest
- [ ] 8.5 Document the operator workflow in `docs/developer/esp32.md`, and how a tagged release lands in the published catalog in `RELEASING.md`
- [ ] 8.6 Document the trust model where an operator will see it: the update order is authenticated, the catalog fetch is HTTPS-verified, the node's own fetch is plain HTTP protected by the digest, and images are **not signed** — so a compromised catalog origin is the residual supply-chain risk (design Risks)
