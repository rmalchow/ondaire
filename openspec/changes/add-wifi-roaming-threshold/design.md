## Context

### Where the firmware is now

`netif_wifi_start()` in `esp32/main/netif.c` builds a `wifi_config_t`, and as of the
scan fix it sets:

```c
wc.sta.scan_method = WIFI_ALL_CHANNEL_SCAN;   // survey every AP, not first-match
wc.sta.sort_method = WIFI_CONNECT_AP_BY_SIGNAL;
wc.sta.rm_enabled  = 1;   // 802.11k/v where the AP offers it
wc.sta.btm_enabled = 1;
```

The `WIFI_EVENT_STA_DISCONNECTED` handler in the same file calls `esp_wifi_connect()`
immediately, which — now that the scan is all-channel and signal-sorted — performs a
full survey and picks the best AP. So the *connect* path is correct.

`netif_rssi()` already exists and reads the connected AP's RSSI via
`esp_wifi_sta_get_ap_info()`; `status.c` reports it to the master.

### What is missing

Nothing ever causes a connected node to reconsider. Wi-Fi association is sticky: a
station stays with its AP until the link fails outright, and a link at −85 dBm does
not fail outright — it degrades, retransmits, and eats airtime, which for a real-time
audio stream is worse than a clean failure would be.

### The primitive this is built on

`esp_wifi_set_rssi_threshold(int32_t rssi)` — present in the pinned
`espressif/idf:release-v5.4` image at
`components/esp_wifi/include/esp_wifi.h:1393` — posts
`WIFI_EVENT_STA_BSS_RSSI_LOW` when the connected AP's *average* RSSI crosses below
the given value. Two properties matter:

1. It watches the **connected** AP, so it cannot prevent an association the way
   `threshold.rssi` can. There is no lockout failure mode.
2. It is **one-shot**: the IDF header states the API must be called again to receive
   another event. Re-arming is therefore not a detail — a roaming implementation that
   forgets to re-arm works exactly once per boot and then silently stops, which is a
   bug that would not show up in any short test.

### The 802.11k/v caveat carried over

The access points on this network are mixed: the Broadcom AP3600s support 802.11v
BTM (the standard's own "you should move to this AP" mechanism), and the WR3000
"music" APs do not — BTM was observed as unsupported for these clients. `rm_enabled`
and `btm_enabled` are already set and cost nothing where they work, but this design
cannot rely on them. Everything below is client-driven and needs no AP cooperation.

## Goals / Non-Goals

**Goals:**

1. A node whose signal has become poor relocates to a better access point on the same
   SSID, by itself.
2. A node never disconnects itself from the only access point in range.
3. A node never ping-pongs between two access points of similar strength.
4. Roaming does not interrupt audio that is playing, unless the link is already
   failing badly enough that playback is suffering anyway.
5. The threshold is configurable per node, and the whole behaviour can be switched
   off.

**Non-Goals:**

- **Fast/seamless roaming (802.11r).** A re-association drops frames; this design
  accepts a brief gap and schedules it for when it is least harmful, rather than
  trying to eliminate it.
- **Relying on 802.11k/v.** Half the network's APs do not support BTM. Those bits
  stay set as a free win where available and are load-bearing nowhere.
- **Roaming between SSIDs, or band steering between 2.4 and 5 GHz as a policy.** The
  node considers access points advertising its configured SSID. If two of them are on
  different bands, the signal comparison decides, and no band preference is encoded.
- **Setting an association floor by default.** Explicitly out of scope; see D4.

## Decisions

### D1 — Event-driven threshold, not a polling task

**Decision.** Arm `esp_wifi_set_rssi_threshold()` with the configured value after
association, act on `WIFI_EVENT_STA_BSS_RSSI_LOW` in the existing `on_wifi` handler
in `netif.c`, and re-arm afterwards.

**Why not poll `netif_rssi()` on a timer.** A polling task costs a task, a stack, and
a wake-up on a device where `app_main.c` documents having had to fight for contiguous
internal RAM against the Wi-Fi driver's buffers. The IDF primitive does the averaging
in the driver and delivers an event, which is strictly less code and strictly less
RAM. There is no capability polling would add.

**Re-arming is a first-class requirement, not cleanup.** The API is one-shot by
documented design. The implementation must re-arm after every event — including after
a roam attempt that decided not to move — and a test should verify that a second
threshold crossing still produces an event.

### D2 — Scan on the event, and move only for a *meaningfully* better AP

**Decision.** On the event, perform an all-channel scan for the configured SSID and
reconnect only if the best candidate beats the current AP by a hysteresis margin.
Otherwise stay put and re-arm.

**Why the margin, specifically.** This is the difference between a feature and a
regression. Two access points at −78 and −76 dBm are, from a station's point of view,
the same access point with noise on top; RSSI readings fluctuate by several dB as
people move around a room. A rule of "move to the strongest" makes a node
re-associate every time the noise flips the ordering, and every re-association drops
audio frames. The margin must be comfortably larger than the natural fluctuation, so
that a roam means the environment genuinely changed rather than a measurement did.

**Why "stay put if nothing is better" is not obvious but is essential.** The naive
reading of "the signal is below the threshold" is "this connection is bad, drop it".
That is wrong: for a speaker in a far room, the weak AP may be the *only* AP, and
disconnecting from it achieves nothing except an outage. The threshold is a trigger
to *look*, never a reason to *leave*. This is the same distinction that made
`threshold.rssi` the wrong tool (D4), and it is worth stating twice because getting
it backwards produces a node that disconnects itself from the network in exactly the
situation where it can least afford to.

**Cost of the scan, acknowledged.** An all-channel scan takes time and interrupts
reception on the current channel while it runs. That is a real audio risk, which is
why the scan is gated by D3 and rate-limited so a node hovering at the threshold does
not scan continuously.

### D3 — Playback gates the roam, with an escape hatch

**Decision.** While audio is playing, a roam (and the scan preceding it) is deferred.
The exception is a signal so poor that the audio path is already failing, where a
brief deliberate gap is better than sustained degradation.

**Why defer.** Both halves of a roam hurt a live stream: the scan leaves the current
channel, and the re-association drops frames outright. Doing that mid-song to fix a
signal that is merely mediocre trades a continuous small problem for an immediate
audible one.

**Why the escape hatch.** A node at −88 dBm that is inserting silence and dropping
late frames is not "playing" in any sense worth protecting. Deferring indefinitely
because the node is technically streaming would mean the feature never fires in the
one case it is most needed. The threshold for "already failing" should be derived
from signals the firmware already has rather than invented — the node knows its own
silence and late-frame counts, and `tweak-wifi-performance` is adding exactly this
telemetry.

**Alternative considered: roam only when idle, no exception.** Simpler, and safe. It
was rejected because a speaker that is playing most of the evening would never get
the chance to fix itself during the evening, which is when it matters. The exception
is narrow and conditioned on evidence that the current link is already not working.

### D4 — The association floor stays off, and is a separate setting if ever wanted

**Decision.** `wc.sta.threshold.rssi` remains unset by default. The `min_rssi`
configuration value drives the **roaming trigger** only. If an association floor is
ever exposed, it is a distinct setting, derived to sit safely below the roaming
threshold.

**Why they must not be the same value.** They have opposite failure directions. The
roaming trigger says "below this, go looking for better" — set it too high and the
node scans more than necessary, which is wasteful but recoverable. The association
floor says "below this, refuse to connect" — set it too high and the node cannot join
the network at all and drops into the captive portal, which needs physical
intervention. A single value serving both would have to be tuned for the more
dangerous of the two, which would make it useless for the other.

**Why not expose a floor at all right now.** No failure mode currently calls for one.
The scan fix already makes the node prefer the strongest AP at association time,
which is what a floor would approximate less safely. Adding a knob whose worst
outcome is "speaker unreachable without a USB cable" needs a motivating problem, and
there is not one.

### D5 — Conservative default, and an explicit off switch

**Decision.** `min_rssi` ships with a conservative default — low enough that it fires
only for genuinely poor links — and a reserved value meaning "disabled", which
disarms the threshold entirely.

**Why a conservative default rather than an aggressive one.** The failure mode of too
low a threshold is that a badly-placed speaker stays badly placed, which is the
status quo — no worse than today. The failure mode of too high a threshold is nodes
scanning and re-associating in normal conditions, dropping audio on speakers that
were working fine. An unattended default should fail toward the status quo.

**Why an off switch is required and not a nicety.** This is behaviour that acts on
its own, on a device that is hard to reach, in an environment the developer cannot
see. When it misbehaves in someone's house, the fix has to be "turn it off from the
master", not "wait for a firmware release". The disabled value is the feature's own
rollback.

### D6 — The setting lives in `ens_config_t` like everything else

**Decision.** `min_rssi` is a normal configuration field: in the struct, persisted to
NVS, range-validated in `config_validate()`, exposed by the console's `get`/`set`,
and therefore automatically exposed over the management API once
`add-node-management-api` refactors the config verbs to be transport-independent.

**Why this is worth stating.** It means this change needs no bespoke plumbing and
gains network configurability for free from the other change — but it also means the
validation must be right, since `config_validate()` is the single chokepoint (that
change's design D4 relies on the same property). A sensible range check that also
admits the disabled value belongs there.

## Risks / Trade-offs

**[Ping-ponging between two similar APs]** → The hysteresis margin in D2, sized
comfortably above normal RSSI fluctuation, plus rate-limiting on how often a scan may
run. This is the failure that would make the change a net regression, so it deserves
a deliberate test with two APs at similar strength rather than a reasoned argument.

**[The scan itself glitches audio]** → D3 defers scanning while playing except when
the link is already failing, and the scan is rate-limited. Residual risk is a scan
that coincides with playback starting.

**[The one-shot API is not re-armed and roaming silently stops after the first
event]** → Called out in D1 as a requirement with its own test. This is the kind of
bug that passes every short test and fails in a house a week later.

**[A node roams to an AP that is stronger but worse]** → Signal strength is a proxy
for link quality, not the thing itself: a strong AP with many clients can carry less
throughput than a weaker idle one. Accepted — the firmware has no visibility into AP
load without 802.11k, which half the network's APs do not support. The off switch
(D5) is the mitigation if this bites.

**[A node disconnects itself from the only AP in range]** → Prevented structurally by
D2: the threshold triggers a *look*, and the node reconnects only to a strictly better
candidate. This is the most dangerous plausible misreading of the feature and the
implementation should make it impossible rather than merely avoided.

**[Interaction with the reconnect path]** → `WIFI_EVENT_STA_DISCONNECTED` already
calls `esp_wifi_connect()` immediately. A deliberate roam disconnect must not be
mistaken for a link failure and race the reconnect handler into a different decision;
the roam path and the reconnect path need to agree on who is driving.

## Migration Plan

1. **The setting first**: `min_rssi` in `ens_config_t`, NVS, validation, console
   `get`/`set`, with a default that disables the behaviour. At this point nothing
   changes at runtime and the field can ship harmlessly.
2. **Arm and observe**: handle `WIFI_EVENT_STA_BSS_RSSI_LOW` and *log only* — no
   scanning, no roaming. Deploy to a bench board and confirm the event fires when
   expected and that re-arming works, before any code acts on it.
3. **Scan and decide**: add the scan, the hysteresis comparison, and the
   stay-put-if-nothing-better rule, still without the playback gate.
4. **Playback gating** (D3), which needs the player's playing state and the
   already-failing signal.
5. **Enable the conservative default** only after the above has run on a real node
   across a range of positions.

**Rollback strategy.** The disabled value (D5) is the rollback and it is
operator-reachable, which matters because the misbehaviour this feature could cause
happens on nodes that are hard to reach. Nothing else in the firmware depends on the
roaming logic, so removing it is removing it.

## Open Questions

1. **What are the actual numbers?** The threshold default, the hysteresis margin, and
   the scan rate limit are all stated as properties here rather than values, because
   picking them from an armchair is how this feature becomes a regression. They should
   come from measurements on the real network — which the RSSI telemetry from
   `tweak-wifi-performance` makes straightforward to collect.
2. **What exactly counts as "the audio path is already failing" (D3)?** Late-frame and
   silence-insertion counters are the obvious candidates, and the node already
   maintains both, but the specific condition needs to be chosen against real data.
3. **Should a roam be reported to the master?** The RSSI telemetry makes the effect
   visible, but not the cause — an operator seeing a brief audio gap has no way to
   know a roam caused it. A counter in `STATUS` would be cheap and would make the
   feature debuggable from the master rather than from a serial console.
4. **Does the deliberate-roam disconnect need to suppress the reconnect handler?**
   Flagged under Risks; the answer depends on whether `esp_wifi_connect()` to a
   specific BSSID is used, or a plain reconnect after the scan has updated the
   driver's view.
