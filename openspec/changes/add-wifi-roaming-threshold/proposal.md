## Why

ESP32 speakers cling to whichever access point they first associated with, even when
a much closer one is available on the same SSID. A sibling investigation of the
network's Cudy access points traced the cause into this repo's firmware, and part of
it is already fixed: `netif_wifi_start()` in `esp32/main/netif.c` now sets
`scan_method = WIFI_ALL_CHANNEL_SCAN` and `sort_method = WIFI_CONNECT_AP_BY_SIGNAL`,
so a node surveys every access point and associates with the strongest instead of
taking the first answer it hears (the ESP-IDF default, `WIFI_FAST_SCAN`, stops at the
first match — usually the AP the node just left, since that one is warm and on the
same channel).

That fixes **where a node lands when it connects**. It does nothing about **a node
that is already connected and has become badly placed**, which is the situation that
actually degrades listening. A speaker associates with the near AP, someone closes a
door, the signal drops to −85 dBm, and the node sits there indefinitely: association
is sticky by design, and nothing in the firmware ever re-evaluates it. The audio path
degrades — late frames, silence insertion, the exact symptoms the in-flight
`tweak-wifi-performance` change adds telemetry to diagnose — while a far better
access point sits unused two metres away.

The obvious lever was considered and deliberately rejected when the scan fix landed.
`wifi_sta_config_t` has a `threshold.rssi` field, and the sibling investigation
suggested setting it to −75. It was left out because it is an **association floor**,
not a roaming trigger: a node whose only reachable AP is weaker than the threshold
refuses to associate *at all*, falls through the bounded connect wait in
`app_main.c`, and drops into the captive portal. Hard-coding −75 would strand exactly
the far-room speakers it was meant to help.

ESP-IDF has the right primitive, and the firmware does not use it.
`esp_wifi_set_rssi_threshold()` (confirmed present in the pinned
`espressif/idf:release-v5.4` toolchain) posts a `WIFI_EVENT_STA_BSS_RSSI_LOW` event
when the **connected** AP's average signal falls below a value — no polling task, no
association floor, no lockout risk. That is a roaming trigger, and it is what this
change builds on.

## What Changes

### A configurable minimum-RSSI setting

- A new `min_rssi` field in `ens_config_t` (`esp32/main/config.h`), persisted to NVS
  alongside every other setting and settable over the USB console — and, once
  `add-node-management-api` lands, over the network like any other setting. Making
  this configurable rather than compiled-in is the point: the right threshold depends
  on the house, the access points and where the speaker sits, and it is not knowable
  from the firmware.
- A conservative default, and an explicit "disabled" value so the feature can be
  turned off entirely on a node where it misbehaves.

### Scan and reconnect when the signal goes bad

- The node arms `esp_wifi_set_rssi_threshold()` with the configured value once
  associated. When the event fires, it performs an all-channel scan and — **only if a
  meaningfully better access point exists for the same SSID** — reconnects to it.
- If no better AP is found, the node stays where it is and re-arms. A weak signal is
  not a reason to disconnect from the only AP in range; it is only a reason to look
  for a better one.
- Roaming is suppressed while audio is playing unless the signal is bad enough that
  playback is failing anyway, because a re-association drops frames and a deliberate
  gap mid-song is worse than a slightly weak stream.

### Association floor stays off by default

- `threshold.rssi` — the association floor that was deliberately omitted — remains
  unset unless the operator explicitly configures one, and if set it is derived to sit
  safely below the roaming threshold. The roaming trigger and the association floor
  are two different knobs and conflating them is the mistake this change exists to
  avoid.

### Visibility

- The reason for a roam, and its outcome, are logged; the existing `STATUS` RSSI
  telemetry from `tweak-wifi-performance` already makes the before/after visible from
  the master.

## Capabilities

### New Capabilities

- `wifi-roaming`: a node monitors its connected signal strength against a configured
  threshold and relocates to a better access point on the same SSID when one exists,
  without disconnecting itself from the only AP in range and without interrupting
  playback unnecessarily.

### Modified Capabilities

(none — `openspec/specs/` is empty. This change is adjacent to the in-flight
`tweak-wifi-performance` change, which adds the RSSI telemetry that makes a roam's
effect observable, but does not alter its requirements.)

## Impact

**ESP32 firmware** (`esp32/`):
- `main/netif.c` / `netif.h` — arm the RSSI threshold, handle
  `WIFI_EVENT_STA_BSS_RSSI_LOW`, perform the scan-and-decide, re-arm
- `main/config.c/h` — the `min_rssi` field, its default, its NVS persistence and its
  validation range
- `main/console.c` — expose it in `get`/`set`
- `main/player.h` or equivalent — a way for the roaming logic to ask whether audio is
  currently playing

**Docs**: `docs/developer/esp32.md` — the setting, what it does, and the distinction
between the roaming threshold and the association floor.

**Interaction with in-flight work**: `tweak-wifi-performance` adds RSSI to `STATUS`,
which is how the effect of this change is measured. This change is independently
shippable and does not depend on it, but validating it is much easier with it.

**Risk**: a roaming implementation that decides badly is worse than none — a node
that ping-pongs between two similar-strength access points re-associates repeatedly
and drops audio every time. The hysteresis and the same-SSID/better-AP-only
conditions are not refinements; they are what separates this change from a
regression. See design.md.
