## Why

Updating an ondaire playback node's firmware today means physically walking to the
speaker, unplugging it, carrying it to a laptop, plugging in a USB-C cable, and
driving the web flasher at `site/dist/flash.html`. That is tolerable for one bench
board. It is not tolerable for the thing this project actually is: a house full of
speakers screwed to shelves, tucked behind furniture, or built into a lamp — several
of which are on different floors and one of which is inside an enclosure that has to
be unscrewed. The firmware ships as ten separate board profiles
(`esp32s3-amped`, `esp32s3-hifi-plus`, `esp32s3-louder`, …), so a fleet update today
is ten different images and one trip per speaker.

The result is that firmware fixes do not get deployed. The Wi-Fi roaming fix in
`esp32/main/netif.c` — nodes clinging to a distant access point instead of the near
one — is a two-line change that would visibly improve audio on the far speakers, and
it will sit undeployed on every already-installed node until someone dismantles a
shelf. Every future firmware fix inherits the same fate. A project whose whole point
is *many* small networked speakers needs a way to update them *over the network*.

Everything needed to do this safely is already in place and unused:

- **The flash layout is already dual-OTA.** `esp32/partitions.csv` defines two app
  partitions, `ota_0` at offset `0x20000` and `ota_1` at `0x1F0000`, each `0x1D0000`
  (1.8 MB) — plus an `otadata` partition at `0xF000` that records which of the two
  the bootloader should run. ("OTA" here is ESP-IDF's term for *over-the-air update*;
  the two-partition scheme means a node writes the new firmware into the slot it is
  **not** currently running from, then flips a pointer, so a download that dies
  halfway leaves the running firmware untouched.) A built image is currently
  `0xF4460` bytes — about 1 MB — so it fits in either slot with 47 % to spare.
- **The ESP-IDF component that drives it is already a declared dependency.**
  `esp32/main/CMakeLists.txt:40` lists `app_update`. Nothing in the firmware calls a
  single function from it.
- **CI already builds the exact artifact an OTA needs.** The `.firmware-template`
  job in `.gitlab-ci.yml` runs `cp "build-$BOARD/ondaire-node.bin"
  "../fw/ondaire-app-$BOARD.bin"` — the *app-only* image (just the application, no
  bootloader or partition table), which is precisely what gets written into an OTA
  slot. The other artifact it produces, `ondaire-fw-$BOARD.bin`, is the merged
  flash-everything image used by the USB web flasher; that one is **not** usable for
  OTA.
- **There is already a control channel from the master to every node.** The v2
  control plane (`esp32/main/control.c`, `internal/playback/remote.go`) carries
  `ATTACH`/`SETVOL`/`SETDELAY` commands from the master to each node's control port
  over UDP, and `STATUS` telemetry back. Adding one more command type is a
  well-trodden path in this codebase.

What is missing is the update itself: nothing tells a node to fetch new firmware,
nothing serves the image on the LAN, nothing stops a node from flashing an image
built for a *different* board (which would leave a speaker running firmware that
drives the wrong DAC on the wrong pins — a brick, recoverable only over USB, which
is the exact trip we were trying to avoid), and nothing recovers a node whose new
firmware boots but cannot rejoin the network.

## What Changes

The master becomes the fleet's firmware server, and the operator presses a button in
the web UI. Concretely:

### The node learns to say what it is running

- ESP32 nodes gain three mDNS TXT keys on their `_ondaire._tcp` advert
  (`esp32/main/mdns_adv.c`): `ver` — the running firmware version, read from
  ESP-IDF's application descriptor — `board` — the board profile
  (`esp32s3-amped`, `esp32s3-hifi`, …) — and `ota=1`, a positive statement that this
  firmware implements the update order. `ver` is not a new key: Go nodes already
  advertise it and `internal/discovery/parse.go:78` already parses it into
  `Peer.AppVersion`; the ESP32 firmware simply never set it, so every ESP32 node
  currently shows up with an empty version. `board` and `ota` are new, and gain
  `Peer.Board` and `Peer.OTA` fields.
- Without these, the master cannot answer "which of my nine speakers are out of
  date, and which image does each one need?" — so this is the precondition for
  everything else.
- **A node must say it can be updated; the master never guesses.** The version alone
  does not answer the question. `ver` and `board` ship independently of the update
  path (§2 below is deliberately separable), so firmware will exist that names a
  version and cannot take an update — and a node's control-plane dispatch silently
  ignores commands it does not understand, so an order sent to one would vanish and
  leave a speaker apparently updating forever. A node advertising no `ota=1` is
  therefore reported as **not updatable** — a third state, distinct from *up to date*
  and *out of date* — and the master offers it no update and refuses a request naming
  it. Every speaker already installed is in exactly that state today, and that is not
  a fault: it plays music perfectly well, it just still needs the USB cable.

### Firmware comes from a published catalog, or from the operator

- **`ondaire.net` publishes a firmware catalog**: a structured JSON index listing,
  per board profile, every available version with its download URL, SHA-256 and size.
  CI already builds the images this indexes (`fw/ondaire-app-<board>.bin`); the site
  gains the index that describes them.
- **The catalog URL is configurable on the master**, defaulting to the public site. A
  hard-coded domain would make the project's firmware supply an operator-unroutable
  single point of failure — a site outage, a fork, an air-gapped install, or simply
  not wanting speakers to talk to a server you do not control. As a setting, all of
  those are a config change.
- **The operator can also upload a custom image** straight to the master, for a
  locally-built firmware, a board profile that does not exist upstream, or a fix that
  will never be published. Without this, every such case falls back to the USB
  flasher — the trip this whole change exists to delete.
- **The master caches images and re-serves them to nodes over plain HTTP** on the LAN
  at `GET /firmware/<board>/<version>.bin`. The internet-facing hop, with TLS and
  certificate validation, happens on the master, which has a TLS stack and disk to
  spare; the node's hop is plain HTTP, with integrity carried by the SHA-256 the
  master learned from the HTTPS-verified catalog and the node checks over the received
  bytes. So the trust chain reaches the node without the node ever speaking TLS.
- **Speakers keep updating with no internet.** A cached image installs offline, and
  nodes never need a route off the LAN. One download also serves a whole fleet of
  same-board speakers rather than one per speaker over the household uplink.
- Catalog-sourced and operator-uploaded images stay **distinguishable**: one had its
  digest verified against an HTTPS-fetched index, the other vouches only for the bytes
  that arrived.

### An authenticated HTTP request carries the order

- The master triggers an update with an authenticated `POST /api/update` to the
  node's own management API — the endpoint specified by the companion change
  `add-node-management-api` — carrying the image URL, its SHA-256 digest, its length,
  and the board name the image was built for. The node answers immediately with
  acceptance or a specific refusal.
- **This supersedes an earlier revision of this proposal**, which sent the order as an
  unauthenticated UDP `UPDATE` packet (`0x37`) on the control plane and accepted
  "anyone on the LAN can install arbitrary firmware" as a documented risk. That risk
  is not acceptable, and closing it requires authentication, which requires a
  request/response channel. Moving to HTTP removes the new packet type, its payload
  codec, its replay window, and its fire-and-forget retry logic — and gives the master
  a real answer instead of a hope. See design.md D2.

### The node installs it safely

- A new firmware module `esp32/main/ota.c` performs the update on a dedicated
  low-priority task: refuse if the board name does not match the running board;
  refuse if the digest already matches what is running; stream the image into the
  inactive OTA slot; verify the SHA-256 and ESP-IDF's own image header; set the boot
  partition; reboot.
- **Refuse to update while audio is playing.** A multi-hundred-KB download on a node
  that is decoding Opus and driving I2S in real time is a glitch risk, and rebooting
  mid-song is user-visible. A node that is playing rejects the command with a reason;
  the master surfaces that and the operator retries when the room is idle.
- **Rollback protection.** Enabling
  `CONFIG_BOOTLOADER_APP_ROLLBACK_ENABLE` makes the bootloader treat a newly-flashed
  image as *pending verification*: if the new firmware does not explicitly declare
  itself healthy, the next reboot reverts to the previous slot automatically. The
  node declares itself healthy only after it has re-associated to Wi-Fi, obtained an
  IP, and re-registered its mDNS advert — i.e. after it has proven it is still
  reachable, not merely that it booted. A firmware that boots into a Wi-Fi failure
  therefore self-recovers instead of requiring the USB trip.
- Update progress and outcome are reported back to the master over the existing
  `STATUS` channel as a small additive extension (a phase byte and a progress
  percentage), following the same
  decode-as-a-minimum-length rule the v2 health telemetry already uses, so old and
  new firmware and old and new masters keep interoperating.

### The operator gets a button

- `GET /api/firmware` lists what is available per board — cached, catalog-available,
  and uploaded — and the per-node status DTO gains the node's running version, its
  board, and its live update phase.
- `POST /api/firmware/upload` accepts a custom image. **Note:** `internal/api/api.go:88`
  currently applies `bodyLimitMiddleware(1 << 20)` globally ("§9 no large uploads"),
  and a firmware image is ~1 MB — right on that boundary. This route needs an explicit
  exemption or upload will fail, increasingly often as images grow.
- `POST /api/playback/update` triggers an update for **one** node. There is
  deliberately no "update everything" action: a firmware update reboots a speaker,
  and the operator decides one room at a time.
- `web/src/components/NodeRow.svelte` gains a firmware row: running version, an
  "update available" affordance, and a progress indicator while an update runs —
  following the existing health-tile pattern.

## Capabilities

### New Capabilities

- `node-firmware-identity`: every playback node advertises the firmware version and
  board profile it is running, and the master surfaces both — so "what is deployed
  where" is answerable without touching a speaker.
- `firmware-distribution`: the master holds per-board firmware images and serves them
  to nodes on the LAN over HTTP, with a content digest that makes the transport
  untrusted.
- `node-ota-update`: a node accepts a master-issued update order, installs it into
  the inactive OTA slot with board-match and digest verification, refuses while
  playing, and automatically rolls back to the previous firmware if the new one
  cannot rejoin the network.
- `firmware-update-control`: the operator-facing surface — see which nodes are
  out of date, trigger an update for one node or the whole fleet, and watch it
  progress.

### Modified Capabilities

(none — `openspec/specs/` is empty; no prior specs exist for these areas. The
`node-health-telemetry` capability being introduced by the in-flight
`tweak-wifi-performance` change touches the same `STATUS` payload; see design.md for
how the two extensions are ordered so they do not collide.)

## Impact

**Wire protocol** — `docs/developer/player-protocol.md` §6: `STATUS` payload extended
additively (v2 108 B → v3 110 B) to carry update phase and progress. Backward
compatible in both directions by the existing minimum-length decode rule. **No new
control-plane packet type** — the update order travels over the node's authenticated
HTTP management API instead.

**ESP32 firmware** (`esp32/`):
- new `main/ota.c` + `main/ota.h` (the update state machine)
- `main/wire.c/h` — `STATUS` v3 encode
- `main/mgmt.c` — the update endpoint handler (server itself comes from
  `add-node-management-api`)
- `main/mdns_adv.c` — advertise `ver` and `board`
- `main/status.c` — carry the update phase/progress
- `main/app_main.c` — the post-boot health check that cancels rollback
- `sdkconfig.defaults` — `CONFIG_BOOTLOADER_APP_ROLLBACK_ENABLE`,
  `CONFIG_ESP_HTTP_CLIENT_ENABLE_*` as needed
- `boards/board_*.h` — a `BOARD_PROFILE` string per board (the CI `BOARD` name;
  distinct from the existing human-facing `BOARD_NAME`)
- `main/CMakeLists.txt` — `esp_http_client` alongside the already-present `app_update`

**Go master**:
- new `internal/firmware/` — the catalog client (fetch and parse the JSON index over
  HTTPS), the image cache (download, verify against the catalog digest, store), the
  upload path, and provenance tracking
- `internal/stream/control.go` — `StatusPayload` v3 fields
- the OTA trigger calls the node's authenticated management client (from
  `add-node-management-api`); no change to `remote.go` or `driver.go`
- `internal/api/api.go`, `handlers.go`, `deps.go`, `dto.go` — the firmware routes and
  DTO fields
- `internal/discovery/discovery.go` + `parse.go` — `Peer.Board`

**Web UI**: `web/src/components/NodeRow.svelte` (firmware row), plus the stats
plumbing in `web/src/lib/stats.svelte.js`.

**Site** (`site/`): publish the firmware catalog JSON at a stable URL, generated from
the same CI artifacts the web flasher's per-board manifests already come from.

**Docs**: `docs/developer/player-protocol.md`, `docs/developer/esp32.md`,
`RELEASING.md` (how a tagged release lands in the published catalog).

**Depends on**: `add-node-management-api`, which provides the authenticated HTTP
surface this change's trigger rides on. That change must land first.

**Risk**: this is the one feature in the project that can render an installed
speaker unusable without a USB cable. The board-match check, the digest
verification, and the rollback-on-failed-rejoin are not polish — they are the
feature. See design.md.
