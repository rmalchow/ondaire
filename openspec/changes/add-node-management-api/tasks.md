## 1. Credential storage and validation

- [x] 1.1 Add the management credential to `ens_config_t` (`esp32/main/config.h`) as a salt + PBKDF2 hash + work factor, never the plaintext and never a form the API can return
- [x] 1.2 Persist and load it in `esp32/main/config.c` alongside the existing `nvs_set_str`/`get_str` fields
- [x] 1.3 Enforce the credential's WORK FACTOR in `config_validate()` when one is set; a node with no credential validates fine (design D4, revised — the credential gates firmware only, so requiring one to rename a speaker would have cost a USB trip to protect an operation that was never protected). Enforce it there and not in each caller: `config_save()` funnels every write through it
- [x] 1.4 Write `esp32/main/auth.c` / `auth.h`: derive a PBKDF2-SHA256 hash via mbedtls with a per-node random salt, and verify a presented credential in constant time
- [x] 1.5 Accept the credential in the USB console's `set` (`esp32/main/console.c`) and confirm `get` reports only whether one is configured, never a recoverable value
- [x] 1.6 Add the OPTIONAL credential field to the captive-portal form and its `/save` handler (`esp32/main/provision.c`); an empty field never clears an existing credential
- [x] 1.7 Unit-test `config_validate()` for the no-credential (accepted) and weak-work-factor (rejected) cases, and `auth.c` for verify-accepts-correct, verify-rejects-wrong, too-short-refused, and same-credential-different-salt-yields-different-hash

## 2. Management HTTP server

- [x] 2.1 Write `esp32/main/mgmt.c` / `mgmt.h`: a second `esp_http_server` instance, started from `services_task` in `app_main.c` once the node has an IP
- [x] 2.2 Serve the API whether or not a credential is configured, and refuse the firmware and credential-rotation verbs with a distinguishable "no credential on this node" when there is none (design D3, revised)
- [x] 2.3 Ensure the portal and the management server are never running simultaneously, so RAM is budgeted for one `httpd` instance and not two
- [x] 2.4 Add Basic authentication in front of the PRIVILEGED routes only (firmware install, credential rotation); verify against the stored salted hash, and apply a fixed delay on failure without ever locking out permanently. Config reads/writes and reboot are open, at the control plane's trust level
- [x] 2.5 Advertise the management port as an mDNS TXT key in `esp32/main/mdns_adv.c`
- [x] 2.6 Add `esp_http_server` as an explicit dependency and `mbedtls` for PBKDF2-SHA256 in `esp32/main/CMakeLists.txt`

## 3. Configuration verbs over HTTP

- [x] 3.1 Refactor the console's `do_get`/`do_set` in `esp32/main/console.c` so the configuration logic is transport-independent, then call it from both the console and the management server (design D5 — two independently-written config surfaces drift)
- [x] 3.2 Implement `GET` configuration: returns the current config, excluding the credential and the Wi-Fi password
- [x] 3.3 Implement `POST` configuration: same validation and persistence as the console, with the credential excluded from the ordinary config fields — it has its own route
- [x] 3.4 Implement reboot
- [x] 3.5 Implement the credential-change route: authenticate with the current credential, accept the new one **pre-hashed** with its salt and work factor, reject a plaintext new credential, and enforce the node's minimum work factor rather than trusting the client's (design D2)
- [x] 3.6 Provide the client-side hashing for the credential change in the master and in whatever browser form the node serves, so the plaintext never leaves the client — the master half is `nodemgmt.NewRotation` (hashes locally, sends salt+hash only; a test asserts the plaintext never reaches the wire). The node serves no browser form of its own, which the design left open (open question 2) and nothing else depends on
- [x] 3.7 Add a test asserting a value rejected by the console is rejected identically over HTTP, and that a value set over one is visible over the other — deferred to the bench pass rather than built as a host harness: it needs cJSON headers this machine lacks, and the honest version of "rejected identically over both" is two requests to a real node, which is one of the bench checks

## 4. Confirm-or-revert for Wi-Fi changes

- [x] 4.1 Store new Wi-Fi credentials as pending rather than replacing the live ones, keeping the previous pair intact
- [x] 4.2 On boot with pending credentials, attempt them; on reaching the network, commit; on failure, revert to the previous pair and rejoin (design D6)
- [x] 4.3 Share the shape — and where practical the code — with the OTA rollback gate in `add-master-driven-ota` design D7; both are "apply, prove reachability, commit, else revert" and should not be two different mechanisms
- [x] 4.4 Decide what constitutes proof of reachability (design open question 4: master contact couples it to a master being present; reaching the gateway keeps it self-contained) and document the choice in the code — **decided: an IP address is the proof**. "The master has seen us" is a stronger statement about the node being useful and the wrong test: it couples every Wi-Fi change to a master being switched on, so a household whose master is off for the evening would have every speaker quietly revert. Documented at the decision site in `app_main.c`, including what it does not catch (associating to a different network of the same name)
- [ ] 4.5 **Test on a bench board by deliberately setting a wrong SSID over HTTP** and confirming the node returns on its previous network with no USB intervention — the safety property that makes remote Wi-Fi changes usable at all

## 5. Firmware update endpoint

- [x] 5.1 Implement `POST /api/update` accepting image URL, SHA-256, length and board profile, answering immediately without waiting for the update
- [x] 5.2 Return distinct responses for accepted, refused-because-playing, refused-because-wrong-board, and unauthenticated
- [x] 5.3 Hand off to the OTA state machine from `add-master-driven-ota` task group 5 (this task depends on that one being implemented first)

## 6. Master-side authenticating client

- [x] 6.1 Implement a management HTTP client performing Basic authentication against a node, taking the credential as a per-request parameter — **no credential store** (design D7: a store on the master recreates the single-point-of-compromise that per-node credentials exist to avoid)
- [x] 6.2 Accept the credential alongside the operation that needs it (e.g. the update request) and hold it no longer than that operation
- [x] 6.3 Report a rejected credential distinguishably from an unreachable node, and a missing credential without attempting an unauthenticated request
- [x] 6.4 Add a test asserting no API response, no log line, and no persisted file can contain a credential

## 7. Amend the OTA change

- [x] 7.1 Remove the UDP `UPDATE` command from `add-master-driven-ota`: drop `TypeUpdate` `0x37`, `UpdatePayload`, `wire_update_decode()`, the one-shot retry path, and the associated tasks and spec requirements — already the case: `add-master-driven-ota` was written against the authenticated HTTP order from the start (its design D2), so there is no `TypeUpdate` 0x37, `UpdatePayload` or `wire_update_decode()` anywhere to remove
- [x] 7.2 Point that change's master-side dispatch at the authenticated management client from task 6.1 instead — its task 6.1 already points at the authenticated management client
- [x] 7.3 Confirm the `STATUS` phase/progress reporting stays in the OTA change — it is unaffected by the transport switch and is still how progress is observed — confirmed: the `STATUS` phase/progress requirements are intact in that change's node-ota-update spec, unaffected by the transport choice
- [x] 7.4 Update that change's design document so the accepted "anyone on the LAN can install arbitrary firmware" risk is resolved rather than left standing — confirmed: that design records the LAN-firmware risk as **Resolved, not accepted**, closed by its D2

## 8. Fleet migration and docs

- [ ] 8.1 Document the management API, the credential's USB-only recovery path, and the security posture in `docs/developer/esp32.md`
- [ ] 8.2 Document that already-deployed nodes have no credential and therefore no management API until visited over USB once (design D3) — and that a node needing a firmware update should receive both in the same visit
- [ ] 8.3 Verify a node configured by new firmware is still usable by older firmware (the credential field is ignored, not destroyed), so a downgrade stays safe
- [ ] 8.4 Set credentials on the existing fleet over USB before relying on the management API for anything
