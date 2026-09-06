## 1. The setting (ships harmlessly on its own)

- [ ] 1.1 Add `min_rssi` to `ens_config_t` (`esp32/main/config.h`) as a signed dBm value, with a reserved value meaning disabled
- [ ] 1.2 Persist and load it in `esp32/main/config.c`, and give it a board default that leaves the behaviour **disabled** (design D5 — an unattended default must fail toward the status quo)
- [ ] 1.3 Range-validate it in `config_validate()`, admitting the disabled value; this is the single chokepoint every write passes through, so it is also what gains the setting network configurability for free once `add-node-management-api` makes the config verbs transport-independent
- [ ] 1.4 Expose it in the USB console's `get`/`set` (`esp32/main/console.c`)
- [ ] 1.5 Confirm a build with the field present and the behaviour disabled is byte-for-byte equivalent in runtime behaviour to today

## 2. Arm and observe — no acting on it yet

- [ ] 2.1 Call `esp_wifi_set_rssi_threshold()` with the configured value once associated, skipping it entirely when the setting is disabled
- [ ] 2.2 Handle `WIFI_EVENT_STA_BSS_RSSI_LOW` in the existing `on_wifi` handler in `esp32/main/netif.c` and **log only** — no scan, no roam
- [ ] 2.3 Re-arm the threshold after every event: the IDF API is one-shot by documented design, and forgetting this yields a feature that works exactly once per boot and then silently stops (design D1)
- [ ] 2.4 Add a test or bench procedure that confirms a **second** threshold crossing still produces an event — the specific bug that passes every short test
- [ ] 2.5 Deploy to a bench board, walk it out of range, and confirm the event fires at roughly the configured value

## 3. Scan and decide

- [ ] 3.1 On the event, run an all-channel scan filtered to the configured SSID
- [ ] 3.2 Compare the best candidate against the current AP's RSSI and re-associate only if it wins by the hysteresis margin
- [ ] 3.3 Implement the stay-put path explicitly: if nothing is better, remain associated and re-arm. **The threshold is a trigger to look, never a reason to leave** — a node whose only AP is weak must stay on it (design D2)
- [ ] 3.4 Rate-limit scanning so a node hovering at the threshold does not scan continuously
- [ ] 3.5 Reconcile the roam path with the existing `WIFI_EVENT_STA_DISCONNECTED` handler, which calls `esp_wifi_connect()` immediately — a deliberate roam must not race the reconnect handler into a different decision (design Risks; open question 4)
- [ ] 3.6 Log the roam decision and its outcome, including the "found nothing better" case

## 4. Playback gating

- [ ] 4.1 Give the roaming logic a way to ask whether audio is currently playing
- [ ] 4.2 Defer the scan and the re-association while playing, and re-evaluate when playback stops
- [ ] 4.3 Implement the already-failing escape hatch using the node's existing late-frame and silence-insertion counters (design D3), choosing the specific condition against real data rather than an assumed value (open question 2)

## 5. Tuning against the real network

- [ ] 5.1 Collect RSSI data from real speaker positions using the `STATUS` telemetry from `tweak-wifi-performance`, and choose the threshold default, the hysteresis margin and the scan rate limit from measurements (design open question 1 — these are deliberately left as properties, not values, in the design)
- [ ] 5.2 **Test the ping-pong case deliberately**: two access points at similar strength, and confirm the node does not re-associate as their measured ordering fluctuates. This is the failure that would make the change a net regression, so it needs a test and not an argument (design Risks)
- [ ] 5.3 Test the far-room case: a single weak AP, and confirm the node stays connected and never opens the captive portal
- [ ] 5.4 Test a genuine relocation: move a node between the two channel-6 "music" APs and confirm it follows
- [ ] 5.5 Confirm audio is unaffected by a scan that runs while idle, and that a roam during playback happens only under the escape-hatch condition
- [ ] 5.6 Enable the conservative default only after the above has run on a real node across a range of positions

## 6. Visibility and docs

- [ ] 6.1 Consider a roam counter in `STATUS` so an operator seeing a brief audio gap can attribute it (design open question 3) — cheap, and it makes the feature debuggable from the master rather than a serial console
- [ ] 6.2 Document the setting in `docs/developer/esp32.md`, including the distinction between the roaming trigger and the association floor, and why the floor is deliberately not set
- [ ] 6.3 Document the off switch as the operator-reachable rollback for a node where the behaviour misbehaves
