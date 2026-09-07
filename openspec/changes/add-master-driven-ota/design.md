## Context

### What exists today

An ondaire installation is one **master** — the Go binary `ondaire`, running on a Pi
or a NAS — and some number of **playback nodes**. A playback node is either another
copy of the Go binary (a Pi with a DAC hat) or an ESP32-S3 speaker running the
firmware in `esp32/`. This design concerns only the ESP32 nodes: the Go ones are
updated by replacing a binary, which is a solved problem.

The master finds nodes over mDNS: each node advertises `_ondaire._tcp` with TXT keys
carrying its node id, role, control port, name and capabilities
(`esp32/main/mdns_adv.c` builds the advert; `internal/discovery/parse.go` parses it).
Having found a node, the master drives it over the **v2 control plane**: UDP packets
with a 24-byte header (`internal/stream/wire.go`, mirrored byte-for-byte in
`esp32/main/wire.h`) sent to the node's control port. `ATTACH` tells a node which
stream to join, `SETVOL` sets its volume, and so on; the node answers with `STATUS`
telemetry once a second.

That control plane is **soft-state**: `internal/playback/driver.go` re-sends the
node's entire desired state every second, and the node applies each command
idempotently — `esp32/main/control.c` compares each incoming command against the last
one it applied and does nothing if they match. This is why a dropped UDP datagram is
harmless: the next tick repairs it. It is a good design for "what volume should this
speaker be at". It is the wrong design for "install this firmware" — an operation that
takes ten seconds, cannot be interrupted, and ends in a reboot. Recognising that
mismatch is what moved the update order off this plane entirely (D2).

### Constraints that shape everything below

- **4 MB of flash, ~1 MB used per image.** Two 1.8 MB OTA slots plus NVS, otadata
  and phy_init fill the part. There is no room for a third slot, a staging area in
  flash, or a certificate bundle.
- **Real-time audio.** The node decodes Opus and feeds I2S on a deadline. A task
  that hogs CPU or heap for the length of a 1 MB download is an audible glitch.
- **Ten board profiles on one silicon.** `esp32s3-amped`, `esp32s3-hifi-plus`,
  `esp32s3-louder`, … are all ESP32-S3, all accept each other's images, and all have
  different DAC chips on different pins. ESP-IDF's own image validation will happily
  accept an `esp32s3-hifi` image on an `esp32s3-amped` board: same chip, valid
  header, correct checksum. Nothing but our own check stands between a fleet update
  and a silent speaker.
- **The nodes are the things we cannot reach.** Any failure mode whose recovery is
  "plug in USB" has defeated the purpose.

## Goals / Non-Goals

**Goals:**

1. An operator updates a node from the web UI without physical access.
2. A node never installs an image built for a different board.
3. A node never installs a corrupted or truncated image.
4. A node that installs an image which boots but cannot rejoin the network recovers
   by itself, without physical access.
5. An update never interrupts music that is playing.
6. Old firmware + new master, and new firmware + old master, keep working. A fleet is
   updated one node at a time and will be mixed-version for as long as that takes.

**Non-Goals:**

- **Encrypted firmware distribution, or image signing.** No TLS on the image fetch,
  no signed images, no secure boot. The *order* to update is authenticated (D2), and
  the image's integrity is covered by the digest in that authenticated order (D4), so
  an unauthenticated party can neither trigger an update nor substitute the bytes of
  one. What remains unprotected is confidentiality of the image itself, which is
  public firmware, and the case where an attacker who has *already* authenticated
  points a node at a malicious image. Image signing would close that last one and is a
  natural follow-up; the digest field is shaped so a signature over it can be added
  without changing anything else.
- **Updating the bootloader or partition table.** OTA replaces the application only.
  A change to `partitions.csv` still requires the USB flasher — and would, on any
  design, since rewriting the partition table from a running app that lives inside it
  is not survivable.
- **Automatic/unattended updates.** Every update is an explicit operator action. The
  master may *check* the catalog on its own and report what is available; it never
  installs on its own. A speaker that decides by itself to reboot mid-dinner-party is
  a worse product than one that needs a button press.
- **Delta/differential updates.** A full 1 MB image over LAN Wi-Fi takes a few
  seconds. The complexity of a patch format buys nothing here.
- **Updating the Go playback nodes.** Out of scope; they are updated by their package
  manager or container.

## Decisions

### D1 — Three-tier distribution: a published catalog, a master-side cache, plain HTTP to the node

**Decision.** Firmware reaches a speaker through three hops, each chosen for what it
is good at:

1. **`ondaire.net` publishes a catalog** — a structured JSON index of every available
   firmware, per board, with version, download URL, SHA-256 and size. The URL is
   **configurable** on the master, defaulting to the public site.
2. **The master fetches that catalog over HTTPS, downloads images on demand, and
   caches them locally**, verifying each download's SHA-256 against the catalog entry
   before it keeps it. An operator can also **upload a custom image directly to the
   master**, bypassing the catalog entirely.
3. **The node fetches from the master over plain HTTP** on the LAN, verifying the
   digest the master gave it in the update order.

**Why the split at the master, rather than the node fetching from `ondaire.net`
directly.** The master is a full computer with a TLS stack, a certificate store, DNS
and disk. The node is a 4 MB flash part where a root CA bundle competes for space
with the firmware image itself. Putting the internet-facing hop on the master means:

- **TLS terminates where TLS is cheap.** The authenticated, certificate-validated
  fetch from `ondaire.net` happens on the master. The node's hop is plain HTTP over
  the LAN, protected by the digest — which the master learned from an HTTPS-verified
  catalog, so the trust chain reaches the node without the node speaking TLS.
- **Speakers keep working offline.** A cached image installs with no internet
  connection. Nodes never need a route off the LAN, and a household outage does not
  block a fleet update.
- **The operator decides when.** The catalog says what *exists*; nothing installs
  until someone presses a button (see the automatic-updates non-goal). A new release
  appearing on `ondaire.net` changes what the UI offers, never what a speaker runs.
- **One download serves the fleet.** Nine speakers of the same board pull the cached
  copy from the master rather than nine copies over the household's uplink.

**Why the catalog URL is configurable and not hard-coded.** A hard-coded domain makes
the project's firmware supply chain a single point of failure that an operator cannot
route around: a site outage, a domain lapse, a fork, an air-gapped installation, or
simply someone who would rather not have their speakers talk to a server they do not
control. A configurable URL turns all of those from "wait for upstream" into a
setting. It also makes the catalog testable against a local file server rather than
against production.

**Why custom upload as well as a catalog.** The catalog serves released firmware. It
cannot serve a locally-built image — a developer testing a change, a board profile
that does not exist upstream, or a private fix that will never be published. Without
an upload path, every one of those falls back to the USB flasher, which is the trip
this whole change exists to delete. Upload also provides the escape hatch when the
catalog is unreachable and an update is needed anyway.

**Provenance is recorded and must stay distinguishable.** Every image in the store is
tagged as catalog-sourced or operator-uploaded. A catalog image's digest was verified
against an HTTPS-fetched index; an uploaded image's digest is computed from whatever
bytes the operator supplied and vouches for nothing beyond "these are the bytes that
arrived". Collapsing the two would let an uploaded image inherit the trust of a
published one, so the store, the API and the UI keep them apart.

**Worked example.** Master configured with the default catalog URL:

```
GET https://ondaire.net/firmware/index.json
{
  "schema": 1,
  "boards": {
    "esp32s3-amped": [
      { "version": "v0.36.0",
        "url": "https://ondaire.net/firmware/v0.36.0/ondaire-app-esp32s3-amped.bin",
        "sha256": "9f2c…", "size": 1000544 }
    ]
  }
}
```

The UI shows the far-room Amped speaker running `v0.35.9` with `v0.36.0` available.
The operator presses update; the master downloads the image over HTTPS, checks its
SHA-256 against the catalog entry, caches it, and sends the node an authenticated
order pointing at its own LAN address:

```
POST http://192.168.1.42/api/update
{ "url": "http://192.168.1.10:8080/firmware/esp32s3-amped/v0.36.0.bin",
  "sha256": "9f2c…", "size": 1000544, "board": "esp32s3-amped" }
```

**The version still comes from the image, not the filename or the catalog.** The
store reads the embedded ESP-IDF `esp_app_desc_t` from the bytes it holds. A catalog
entry that disagrees with the image it points at is a catalog bug, and the store
should surface it rather than propagate it — which matters most for uploads, where
there is no catalog to cross-check and the embedded descriptor is the *only*
statement of what the image actually is.

**Rejected: the images ship inside the master's binary.** Ten boards × ~1 MB added to
every release, going stale whenever firmware is rebuilt independently of the master,
and no way to add a board without a new master. Rejected.

**Rejected: the node pulls from `ondaire.net` itself.** Costs a TLS stack and CA
bundle in scarce flash, makes a speaker's ability to update depend on the household's
internet rather than on the master two metres away, and inverts control so updates
land when upstream publishes.

**Rejected: an operator-managed directory as the only source.** This was the previous
revision of this decision. It works, and it survives as the cache's on-disk form, but
as the *only* input it makes every routine update a manual file-copying exercise and
gives the UI nothing to say about what is available.

**Rejected: pushing the image over the control plane.** UDP with no retransmission,
ordering or flow control; a reliable 1 MB transfer on top of it is a reimplementation
of TCP.

### D1a — Old versions must stay downloadable, and the current site pipeline cannot do that

**The problem, stated concretely.** The site is shipped as a Docker image
(`site/Dockerfile`), rebuilt and pushed per release. The `site` job in
`.gitlab-ci.yml` stages firmware into it from *the same pipeline*:

```yaml
mkdir -p site/src/assets/firmware
cp fw/ondaire-fw-*.bin site/src/assets/firmware/ 2>/dev/null || true
cp fw/ondaire-app-*.bin site/src/assets/firmware/ 2>/dev/null || true
```

So each published site image contains exactly one version's firmware. When
`ondaire-site:latest` is replaced for `v0.36.0`, the `v0.35.9` images are simply gone
from the live site. A catalog served from there could only ever advertise one version,
which makes an update a **one-way door**.

**Why keeping old versions is not optional.** The rollback in D7 covers exactly one
failure — new firmware that boots but cannot rejoin the network. It does nothing for
the failure that actually needs a downgrade: firmware that joins the network fine and
is *worse* — audio dropouts under load, a regression on one board's DAC, a Wi-Fi change
that works on the bench and not in the far room. That node is healthy, reachable, and
running something you want to take off it. Without an older image still downloadable,
the recovery is the USB trip this entire body of work exists to delete — on every
affected speaker at once, which is the worst possible day to be doing it. Two further
cases: a node offline for a year may want a staged rather than a flying update, and
reproducing a bug reported against an old version means being able to install it.

**Decision: the catalog is published by `ondaire.net`, the images are referenced from
immutable release storage.** The site publishes `index.json` — small, regenerated each
release, listing every retained version. The image URLs in it point at GitLab release
assets, which `.gitlab-ci.yml` already publishes with `expire_in: never` on the
`firmware-release` job. Retention then costs nothing to maintain, because nothing has
to be *kept*: tagged release assets are already permanent, and each release's entry is
simply never removed from the index.

**Why not accumulate firmware inside the site image.** The alternative is to have each
site build inherit the previous release's firmware — a `COPY --from` against the
previously published site image would even work, since Harbor keeps the tags. It is
tempting because it needs no new URLs. It was rejected because it makes every site
build depend on the integrity of an unbroken chain of prior images: one missing tag, one
registry prune, one retagging accident, and the chain silently truncates — and the
symptom is "old firmware quietly disappeared", discovered on the day someone needs it.
It also grows every image by the full history. Referencing assets that are already
immutable is less machinery and fails loudly rather than silently.

**Why not a new object-storage bucket.** Correct, and unnecessary: `expire_in: never`
release artifacts already are that bucket.

**The retention policy is a property of the index, not of storage.** Because the assets
are permanent, "which versions are offered" becomes an editorial decision made when
generating `index.json`: retain at minimum the last few minor releases, plus every
patch release of the current minor. The floor matters more than the exact number — an
index that lists only the newest version reintroduces the one-way door even though the
bytes still exist.

**The master's cache is a second, independent retention layer.** An image the master has
already downloaded stays installable even if it is later dropped from the index or the
origin disappears. That is worth stating because it means an operator who has updated a
fleet always retains the ability to put back what those speakers were running, without
depending on anything upstream. Which in turn means the cache should not evict an image
that is currently running anywhere in the fleet.

### D2 — The update order is an authenticated HTTP request, not a control-plane packet

**Decision.** The master triggers an update with an authenticated
`POST /api/update` to the node's own management API (specified by the companion
change `add-node-management-api`), carrying the image URL, digest, length and board
profile. The node validates and answers immediately — accepted, or a specific
refusal — without waiting for the update to run.

**This decision replaced an earlier one, and the reasoning is worth keeping.** The
first revision of this design added a `UPDATE` packet (`0x37`) to the UDP control
plane, and spent most of this section arguing that it had to be *edge-triggered*
rather than soft-state: every other command on that plane is re-asserted every second
by `internal/playback/driver.go` so a lost datagram self-heals, and re-sending
"install this firmware" once a second would restart the download once a second. That
argument was correct, and it was a warning sign. The control plane is soft-state
*all the way down* — the driver, the node's idempotent `changed` checks in
`control.c`, the whole design — and an operation that has to be carved out as the one
exception is an operation that does not belong there.

Two further problems followed from the same root, and both dissolve under HTTP:

- **The master never learned whether the order arrived.** UDP is fire-and-forget, so
  the design compensated with bounded retries plus inferring acceptance from the
  node's next `STATUS`. With a request/response transport the answer comes back in
  the response, and the retry logic disappears.
- **Authentication had nowhere to live.** A signed UDP command needs an HMAC, a
  nonce, and a replay window — hand-rolled authentication on a transport with no
  session, protecting the single most dangerous operation the device can perform. The
  management API needs authentication anyway for configuration writes, so the update
  endpoint inherits a scheme that browsers and `curl` already speak (see
  `add-node-management-api` design D1) and this change specifies no cryptography of
  its own.

**What is dropped:** `TypeUpdate`/`WIRE_UPDATE` `0x37`, `UpdatePayload` and its codec
on both sides, `wire_update_decode()`, the one-shot dispatch path in `driver.go`, the
retry policy, and the replay-protection question entirely.

**What is kept:** the `STATUS` phase/progress reporting (D8). The trigger changing
transport does not change how progress is observed — `STATUS` already flows once a
second to a master that is already listening, and polling the node's HTTP API for
progress instead would be strictly more work for strictly less.

**The cost, stated honestly.** The node must run an HTTP server permanently rather
than only in captive-portal mode — a task and a few KB of RAM on a part where
`app_main.c` documents having had to fight the Wi-Fi driver for contiguous internal
memory. That cost is paid by `add-node-management-api` for its own reasons, so this
change inherits it rather than causing it. It also makes this change **depend** on
that one, where before it was self-contained.

### D3 — The board name is checked before anything is written

**Decision.** The `UPDATE` payload carries the board profile the image was built for,
as a fixed 16-byte NUL-padded ASCII field. The node compares it against a new
`BOARD_PROFILE` string compiled into each `boards/board_*.h`, and refuses the update
on mismatch before opening the HTTP connection.

**Why a new define rather than the existing `BOARD_NAME`.** `board_esp32s3_amped.h`
already has `#define BOARD_NAME "ondaire-amped-s3"` — a human-facing label. The CI
matrix and the sdkconfig files use a different spelling, `esp32s3-amped`, and *that*
is the name that identifies which image to fetch. Conflating the two would mean the
image-selection key and the display name are the same string, which is exactly the
kind of coupling that breaks the first time someone renames a speaker family for
marketing reasons. Two defines, one purpose each.

**Why check on the node and not only on the master.** The master picks the image by
the node's advertised `board` TXT key, so in the normal path the master is already
correct. The node-side check is the backstop for the abnormal paths: a stale mDNS
cache, an operator pointing an update at a node by id, a hand-crafted packet, a
board whose profile was changed by reflashing. The check costs a `strcmp` and
removes the only unrecoverable failure mode in the feature. It is not redundant; it
is the one that matters.

**Belt and braces.** The node *also* verifies the chip target via ESP-IDF's own
`esp_app_desc_t`, which rejects an ESP32-S2 image on an S3. That catches silicon
mismatch; only the board check catches same-silicon/different-DAC.

### D4 — SHA-256 over the received bytes, checked before commit

**Decision.** The `UPDATE` payload carries a 32-byte SHA-256 digest and a 4-byte
length. The node hashes as it streams into the OTA slot, and calls
`esp_ota_set_boot_partition` only if the final digest and the byte count both match.
A mismatch aborts the update and leaves the boot partition pointing at the running
firmware, which was never touched.

**Why the digest rather than trusting HTTP.** Plain HTTP over Wi-Fi can deliver a
truncated body (the master restarts mid-transfer, the AP drops the connection at
byte 900 000), and a truncated image can still pass ESP-IDF's own header check
because the header is at the front. The digest is what makes the transport
untrustworthy-by-design, which in turn is what lets us skip TLS with a straight face.

**Why SHA-256 specifically.** It is what ESP-IDF already links (`mbedtls`), it is
what the image format already uses internally, and it leaves the door open for D8.

### D5 — Refuse to update while the node is playing

**Decision.** A node whose player reports `PLAYING` rejects `UPDATE` and reports the
rejection reason in `STATUS`. The master surfaces it; the UI says "playing — try when
idle". A node that starts playing *during* a download continues the download (the
download is deliberately paced, see D6) but defers the reboot until playback stops,
with a bounded wait after which it reboots anyway.

**Why not just do it.** Two separate problems. The download competes for Wi-Fi
airtime and heap with a real-time stream — the same resource contention the in-flight
`tweak-wifi-performance` change exists to diagnose. And the reboot is a hard cut in
the middle of a song, in a room where someone is listening.

**Why defer-the-reboot rather than abort-the-download.** Aborting throws away work
and, on a node that is playing most of the time, might never complete. Deferring the
reboot costs nothing: the image is already safely in the inactive slot, and the boot
pointer flip is atomic and instant whenever we choose to do it.

### D6 — The download is paced and runs at low priority

**Decision.** The OTA task runs below the audio and control tasks (`ctrl_rx` is
priority 19, `ctrl_st` is 9; the OTA task sits at 4, alongside the mDNS re-announcer)
and reads in modest chunks with a yield between them, rather than pulling as fast as
the link allows.

**Why.** This mirrors a decision the project already made elsewhere: the in-flight
`tweak-wifi-performance` change paces the TCP prime burst "at the same ~4x-realtime
rate as UDP (previously unpaced/back-to-back)" precisely because an unpaced bulk TCP
transfer bufferbloats a weak Wi-Fi link into a multi-second RTT and a watchdog reset.
An unpaced OTA download is the same bulk transfer with the same consequence. Taking
fifteen seconds instead of five to install firmware is not a cost anyone can perceive;
a watchdog reset mid-update is.

### D7 — Rollback is armed by the bootloader and disarmed by proven network reachability

**Decision.** Enable `CONFIG_BOOTLOADER_APP_ROLLBACK_ENABLE`. After an OTA reboot the
new image runs in state `PENDING_VERIFY`; if it does not call
`esp_ota_mark_app_valid_cancel_rollback()` before the next reset, the bootloader
reverts to the previous slot. The firmware calls that function **only after** it has
associated to Wi-Fi, obtained an IP, and successfully registered its mDNS advert —
the sequence already performed by `services_task` in `esp32/main/app_main.c`.

**Why tie it to network reachability rather than to "we reached `app_main`".** The
whole point of the safety net is the failure we cannot walk to. A firmware that
crashes on boot is caught by either definition. A firmware that boots perfectly and
then cannot join the Wi-Fi — the single most likely way a firmware change bricks a
node in *this* codebase, given that the change that motivated this whole feature is a
Wi-Fi configuration change in `netif.c` — is caught only by the network-reachability
definition. If we marked the image valid at `app_main`, a bad `netif.c` change would
be permanent and would require the USB trip on every node in the house.

**Worked example of the recovery path.** A future edit to `netif_wifi_start()` sets a
`threshold.rssi` that every AP in the house fails. The node installs it, reboots,
runs the new firmware, never gets an IP, never calls
`mark_app_valid_cancel_rollback`, and eventually hits the captive-portal timeout and
the watchdog or an explicit reboot. The bootloader sees `PENDING_VERIFY` and boots the
*previous* slot instead. The node reappears on mDNS running its old version, and the
UI shows it as "rolled back" because its reported version is not the one the master
sent. Nobody unscrews anything.

**Cost, stated.** This adds a genuine failure mode of its own: a node whose network
is merely *slow* to come up on the first boot could roll back a perfectly good image.
The mitigation is a generous window — the node has until it would otherwise give up
and open the captive portal, which `CONFIG_ONDAIRE_STA_CONNECT_TIMEOUT_MS` already
governs, so the OTA verification window inherits an already-tuned timeout rather than
inventing a second one.

### D8 — `STATUS` grows again, additively, and this change goes second

**Decision.** `STATUS` gains 2 bytes at offset 108: an update-phase byte (idle /
downloading / verifying / pending-reboot / failed, plus the failure reason) and a
progress percentage. Payload length 108 → 110.

**Why additive-at-the-end again.** `esp32/main/wire.h` already documents the rule:
"the master decodes v1 as a MINIMUM length and reads the health fields only when
present, so old/new firmware and old/new master interoperate freely." Following the
same rule a second time costs nothing and preserves the mixed-fleet property that
Goal 6 requires.

**Ordering against `tweak-wifi-performance`.** That change is the one that took
`STATUS` from 103 to 108 bytes, and it is partly landed already — `wire.h` and
`internal/stream/control.go` both carry the v2 fields today. This change appends at
108 and must not be implemented against a tree where that change has been reverted or
renumbered. The tasks list makes verifying that the first step.

**Why a phase byte rather than a set of flag bits.** The phases are mutually
exclusive states of one state machine, not independent booleans. A byte with an
enum is honest about that and leaves room for the failure reasons
(`wrong-board`, `bad-digest`, `playing`, `http-failed`, `no-space`), which the
operator genuinely needs — "update failed" without a reason means a trip to the
speaker with a USB cable to read the console, which is the thing we are eliminating.

### D9 — `ver`, `board` and `ota` ride mDNS TXT, not a new packet

**Decision.** Add `ver`, `board` and `ota` TXT keys to the ESP32 advert.

**Why.** `ver` is not even new — `internal/discovery/parse.go:78` already reads it
into `Peer.AppVersion` for every role, with the comment "so the master/UI can spot a
node running stale firmware — the cheap answer to 'is this Pi actually on the new
wire format?'". The ESP32 firmware simply never populated it. Using the mechanism
that already exists, and that already has the exact semantics we want, in preference
to inventing a query packet, needs no further defence. `board` is a one-line
addition alongside it.

**Why not put the version in `STATUS` instead.** `STATUS` only flows from a node the
master has `ATTACH`ed. An idle, unassigned node sends nothing — and an unassigned
node is exactly the one most likely to be forgotten on old firmware. The mDNS advert
is present for every node whether assigned or not.

### D9a — capability is declared, never inferred from the version

**Decision.** A node advertises `ota=1` only when its firmware actually implements the
update order, and the master treats a missing, empty, or any-other-value `ota` key as
*not updatable*. Eligibility requires all three of `ver`, `board` and `ota=1`.

**Why not infer it from `ver`.** The obvious shortcut — "it names a version, so it is
new enough" — fails in the direction that hurts. Consider the fleet as it will actually
look: a node flashed today advertises none of the three keys, so omission alone would
be a sufficient guard *right now*. But `ver` and `board` are shippable on their own
(tasks §2 is deliberately marked independently shippable), so there will be firmware in
the field carrying `ver=v0.41.0 board=esp32s3-amped` and no update path. Against a
version-inferred guard the master would report that speaker as out of date, offer the
button, send the order — and the node, whose control-plane dispatch ignores opcodes it
does not know (the same property that makes the soft-state plane forward-compatible),
would drop it in silence. The operator gets a node stuck reporting "updating" that
never moves, with no failure to explain it: the worst available outcome, and worse than
a plainly greyed-out button. Comparing version numbers instead ("newer than v0.42.0
means capable") only moves the guess: it hard-codes a release boundary into the master,
which then lies about any custom or back-ported build. A capability the node states
about itself cannot go stale that way.

**Why a separate key rather than a version floor in the catalog.** Same reason one
level up: the catalog describes *images*, not *the firmware a given speaker is running
right now*. Only the node knows that, and it costs one TXT key to say it.

**Why `1` and not a version or a feature list.** There is exactly one thing the master
needs to know at discovery time — will this node accept an update order. A richer
capability vocabulary is a plausible future (`ota=2` for, say, delta updates), and
treating "any other value" as not-capable rather than as an error leaves that door
open: an old master meets a future `ota=2` node and declines to update it, which is the
safe reading rather than a wrong one.

**Why the absence of the key is not an error.** A pre-OTA node is a perfectly good
speaker. It plays music, joins groups, takes volume — it simply cannot be updated over
the network, which is the state the entire fleet is in today. Reporting that as a fault
would light up every existing installation with a red badge for a capability nobody had
last week. Reporting it as *not updatable* — distinct from *up to date* and from *out
of date* — tells the operator the one true thing: this one still needs the USB cable.

## Risks / Trade-offs

**[Anyone on the LAN can install arbitrary firmware on a speaker]** → **Resolved, not
accepted.** An earlier revision of this design accepted this risk, on the reasoning
that the control plane already takes unauthenticated `ATTACH` from anyone on the LAN
so the trust boundary did not move. That reasoning understated the change in
consequence — audio nuisance becoming arbitrary code execution on a device inside the
network — and the risk is now closed by D2: the update order requires authentication
against the node's per-node credential. The residual risk is an attacker who has
obtained that credential, which is the same exposure as every other management
operation and is addressed in `add-node-management-api`.

**[An authenticated caller points a node at a malicious image]** → Not defended
against; image signing would be the fix and is listed as a non-goal with the digest
field shaped to accommodate it later. The exposure requires the node's credential
first.

**[An image for the wrong board bricks a speaker]** → Two independent checks (D3:
board profile string; plus ESP-IDF's chip-target check) both run before a single byte
is written, and the write goes to the inactive slot regardless, so even a check that
somehow passed wrongly still leaves the running firmware intact until the boot
pointer flips.

**[A good image is rolled back because Wi-Fi was slow on first boot]** → The
verification window is the already-tuned `CONFIG_ONDAIRE_STA_CONNECT_TIMEOUT_MS`
rather than a new, shorter, invented timeout (D7). A spurious rollback is also
self-announcing: the node reappears reporting its old version and the UI flags it,
so the operator retries rather than being left guessing.

**[The download glitches audio on a node that starts playing mid-update]** → D5
refuses to *start* while playing and D6 paces the transfer so an update that is
overtaken by playback degrades gracefully rather than starving the audio path. The
residual case — playback starting one second after a download starts — is bounded by
the pacing and by the deferred reboot.

**[Edge-triggered `UPDATE` is lost and nothing happens]** → Bounded one-shot retries
(D2), plus the node's reported version staying unchanged, which is visible in the UI.
The failure is inert and observable, which is the acceptable shape for a lost
command.

**[An update turns out to be worse, and there is nothing to go back to]** → The
retention policy in D1a, backed by permanent release assets and the master's own
cache. The failure this guards against is not exotic: it is an ordinary bad release,
and without retention its recovery is a USB visit to every speaker.

**[The retention floor is quietly eroded]** → Retention lives in the index-generation
step, so it degrades silently if that step regresses to "list the newest". A test that
asserts the generated index contains more than one version per board is cheap and
catches it.

**[The catalog host is compromised or the domain is lost]** → The catalog is fetched
over HTTPS with certificate validation, so tampering in transit is covered, but a
compromised origin would serve authentic-looking malicious firmware — the strongest
argument for image signing (listed as a non-goal, with the digest field shaped to
accept a signature later). The configurable URL is the operator's immediate lever: a
lost or distrusted domain is a setting change, not a dead fleet.

**[An uploaded image is malicious or simply wrong]** → Upload requires access to the
master's API, and provenance is recorded so an uploaded image never appears as a
published one. The board-match and digest checks on the node (D3, D4) apply equally
to uploaded images, so the worst case remains "the operator installed something that
does not work on a board they own", recoverable by the rollback in D7.

**[The 1 MiB body limit silently breaks custom upload]** → `internal/api/api.go:88`
applies `bodyLimitMiddleware(1 << 20)` globally, commented "§9 no large uploads". A
firmware image is ~1 MB and sits right on that boundary, so upload will fail — likely
intermittently, as images grow past it — unless the route is explicitly exempted. This
is a concrete, easily-missed breakage rather than a hypothetical.

**[The master serves an image that does not match its filename]** → The version is
read from the image's embedded `esp_app_desc_t`, not from the filename (D1), and the
digest is computed from the bytes on disk. A mislabelled file is caught at scan time,
not at install time on the speaker.

**[Flash wear from repeated updates]** → Each update writes ~1 MB to one of two
slots. NOR flash on these modules is rated for on the order of 100 000 erase cycles;
at a realistic update cadence this is not a real constraint, and it is noted only so
that nobody later builds an automatic hourly update loop on top of this without
thinking about it.

## Migration Plan

0. **`add-node-management-api` lands first.** This change's trigger is an
   authenticated endpoint on the node's management server; without that server and its
   authentication there is nothing to call. The firmware-store and firmware-identity
   steps below are independent of it and can proceed in parallel.
1. **Verify the baseline.** Confirm the `STATUS` v2 (108-byte) layout from
   `tweak-wifi-performance` is present in both `esp32/main/wire.h` and
   `internal/stream/control.go` before appending v3 fields. Also note the pre-existing
   drift where `TypeSetChan` (`0x36`) exists in `internal/stream/wire.go` but not in
   `esp32/main/wire.h` — worth reconciling so the two packet-type tables match, even
   though this change no longer adds one of its own.
2. **Firmware identity first** (`ver` + `board` TXT, `Peer.Board`, UI display). This
   is independently useful and independently shippable: it makes the fleet's firmware
   state visible even before any update path exists, which is also how the operator
   will confirm step 5 worked.
3. **Master-side store and HTTP route.** Also independently testable — `curl` the
   route and check the bytes against the digest.
4. **Firmware OTA path** (`ota.c`, `UPDATE` decode, `STATUS` v3, rollback config),
   validated on a bench board over USB before any installed speaker sees it.
5. **The operator surface** (API routes, `NodeRow.svelte`).

**Rollback strategy for this change itself.** The feature is inert until an operator
presses the button: no automatic updates, no background checks. Backing it out means
not shipping the UI control. The firmware side is the part that must be right first,
because a node running OTA firmware with a bug in `ota.c` is updated by… OTA. Hence
step 4's bench validation gate: the first node to receive an over-the-air update
should be a board on a desk with a USB cable attached, and the update it receives
should be exercised at least once through each failure path (wrong board, bad digest,
playing, and a deliberately Wi-Fi-broken image to prove the rollback in D7 actually
fires) before any speaker on a shelf is targeted.

## Open Questions

1. ~~**Where does the master's firmware directory come from?**~~ **Resolved** by D1: a
   configurable catalog URL defaulting to `ondaire.net`, plus operator upload, with a
   local cache. What remains open is narrower: **how often should the master re-fetch
   the catalog**, and should a fetch failure be surfaced to the operator or kept quiet
   until they ask for an update? Quiet is less noisy; surfaced is more honest when the
   fleet has been unable to see new releases for a month.
5. **How many old versions should the index retain?** D1a sets the floor — more than
   one, at least the last few minors plus the current minor's patches — but the exact
   policy is a judgement about how far back a downgrade is plausibly wanted, and it
   costs nothing to be generous given the assets are permanent either way.
6. **Should the master's cache be pinned to what the fleet is running?** D1a argues an
   image still running on any node should not be evicted, since it is the downgrade
   target. Straightforward, but it needs the cache to know what the fleet runs.
2. ~~**Should the UI offer "update all out-of-date nodes"?**~~ **Resolved: no.** An
   update is one speaker at a time. Updating a house at once would reboot every
   speaker at once, and the sequencing machinery needed to avoid that only exists to
   serve an action nobody asked for. It also removes the only real friction from
   supplying a credential per request (`add-node-management-api` D7) — one node, one
   password, entered with the request.
3. **Does the deferred-reboot bounded wait (D5) need to be operator-visible?** A node
   sitting in `pending-reboot` for an hour because a room is playing continuously is
   correct behaviour that looks like a hang. Probably needs a UI affordance
   ("installed — will apply when idle") rather than a new mechanism.
