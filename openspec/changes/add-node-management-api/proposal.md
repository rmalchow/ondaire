## Why

An ondaire ESP32 speaker is configurable in exactly two ways today, and both of them
require standing next to it:

- **The USB console** (`esp32/main/console.c`) — a line-delimited JSON protocol
  (`{"cmd":"get"}`, `{"cmd":"set","cfg":{…}}`, `{"cmd":"test"}`, `{"cmd":"reboot"}`)
  that the web flasher's "device settings" panel drives over a USB-C cable.
- **The captive portal** (`esp32/main/provision.c`) — an HTTP server that exists
  *only* while the node is unprovisioned or has failed to get an IP. It serves a
  form for SSID, password and name, then self-destructs. Once a speaker is on the
  network, the portal is gone and there is no HTTP surface at all.

So a speaker that is working correctly is a speaker you cannot talk to. Renaming it,
moving it to a new Wi-Fi network, or changing any setting means unplugging it and
carrying it to a laptop. That is the same trip the OTA change
(`add-master-driven-ota`) exists to eliminate for firmware — and it turns out
firmware is not the only thing stuck behind it.

The two problems also share a solution and a blocker. `add-master-driven-ota` as
originally designed sent the update order as an unauthenticated UDP packet on the
control plane, and its design document flagged the consequence as a deliberately
accepted risk: *"anyone on the LAN can install arbitrary firmware on a speaker …
audio nuisance becomes arbitrary code execution on a device inside the network."*
That risk is not acceptable, and the fix — authentication — needs a request/response
channel, which is the same always-on HTTP server a management API needs. Building the
authenticated management API first makes the OTA change both simpler and safe:

- the UDP `UPDATE` command, its payload codec, its replay protection and its
  fire-and-forget retry logic all disappear;
- the master triggers an update by making an authenticated HTTP request to the node,
  the same one a human would make, and gets a real answer back — accepted, rejected
  because the speaker is playing, or rejected because the credentials were wrong.

Nothing new has to be invented for the transport: `esp_http_server` is already linked
into the firmware for the captive portal, and `CONFIG_HTTPD_MAX_REQ_HDR_LEN` is
already tuned in `esp32/sdkconfig.defaults`.

## What Changes

### Every node gets a management password

- A new configuration field holds the node's management credential. It is
  **mandatory**: the captive portal form and the USB console's `set` command both
  require it, and a node with no credential configured serves no management API at
  all rather than serving an open one.
- The credential is per-node, not fleet-wide. Recovering one speaker's flash
  therefore does not hand over every other speaker.
- The USB console remains the unauthenticated recovery path. It requires physical
  possession of the device, which is a stronger check than any password, and it is
  how a forgotten credential is reset. **BREAKING for the recovery story only:** a
  node whose password is lost is recoverable exclusively over USB.

### The node runs an always-on authenticated HTTP management API

- A new module serves a small JSON API over HTTP whenever the node is on the network
  (as opposed to the captive portal, which serves only when it is not). It is
  advertised over mDNS so the master and the operator can find it.
- Authentication is **HTTP Digest**: the password itself never crosses the wire, only
  a hash of it combined with a server-issued nonce. Browsers speak it natively and so
  does `curl`. This is what makes an unencrypted HTTP API on a device with no TLS
  defensible; see design.md for what it does and does not protect, including a real
  trade-off about how the credential must be stored at rest.
- The API exposes the same configuration vocabulary the USB console already uses —
  one configuration model, two transports — plus reboot and the firmware-update
  trigger.

### The OTA update order becomes an authenticated HTTP request

- `POST /api/update` on the node, authenticated, carrying the image URL, its SHA-256
  digest, its length and the board profile. The node answers immediately with
  accepted or a specific refusal.
- `add-master-driven-ota` is amended accordingly: the UDP `UPDATE` command (`0x37`)
  is dropped from that change entirely. The `STATUS` telemetry reporting update phase
  and progress is unaffected and stays there.

### The master learns to hold node credentials

- The master stores each node's management password against its node id, and uses it
  when making management requests. Credentials are stored so that they are not
  exposed through the master's own API.

## Capabilities

### New Capabilities

- `node-management-auth`: a node holds a per-node management credential, requires it
  for every management request, and refuses to expose a management surface at all
  until one is configured.
- `node-management-api`: an always-on HTTP API on the node for reading and writing
  its configuration, rebooting it, and triggering a firmware update — the same
  vocabulary as the USB console.
- `master-node-credentials`: the master stores per-node management credentials and
  authenticates to nodes on the operator's behalf.

### Modified Capabilities

(none in `openspec/specs/` — it is empty. This change does, however, **supersede part
of the in-flight `add-master-driven-ota` change**: the `node-ota-update` capability's
requirements covering the UDP `UPDATE` command are replaced by the authenticated HTTP
trigger specified here. That change's spec is amended in the same commit rather than
left to contradict this one.)

## Impact

**ESP32 firmware** (`esp32/`):
- new `main/mgmt.c` / `mgmt.h` — the always-on HTTP management server
- new `main/auth.c` / `auth.h` — Digest authentication and credential storage
- `main/config.c/h` — the credential field, its NVS persistence, and validation that
  rejects an empty one
- `main/console.c` — accept the credential in `set`; never return it in `get`
- `main/provision.c` — add the required credential field to the portal form
- `main/mdns_adv.c` — advertise the management HTTP port
- `main/app_main.c` — start the management server once the node has an IP
- `main/CMakeLists.txt` — `esp_http_server` as an explicit dependency, `mbedtls` for
  the digest hashing

**Go master**:
- new credential store keyed by node id, excluded from API responses
- a management HTTP client that performs Digest authentication
- the OTA trigger path in `internal/playback/` switches from the control plane to
  this client

**Docs**: `docs/developer/esp32.md` (the management API and the credential's
recovery path), and the security posture section that `add-master-driven-ota`'s
design promised.

**Security posture**: this change closes the single largest hole in the OTA design.
It does not make the node's HTTP API confidential — Digest authenticates the
*request*, it does not encrypt it, so configuration read back over the API (including
the Wi-Fi SSID) is visible to anything on the path. What it prevents is an
unauthenticated party changing anything or installing firmware. See design.md.
