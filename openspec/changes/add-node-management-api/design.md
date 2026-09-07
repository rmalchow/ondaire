## Context

### The two existing configuration surfaces

`esp32/main/console.c` implements a line-delimited JSON protocol over USB-CDC with
four verbs — `get`, `set`, `test`, `reboot` — operating on the `ens_config_t` struct
in `esp32/main/config.h`, which is persisted to the NVS namespace `ondaire`. The web
flasher's device-settings panel drives it. It needs a cable.

`esp32/main/provision.c` runs an `esp_http_server` with three routes (`/`, `/scan`,
`/save`) serving a captive-portal form. It is started from `app_main` only when the
node is unprovisioned or has failed to obtain an IP, and `provision_stop()` calls
`httpd_stop()` when the portal window closes. A working node has no HTTP server.

The relevant consequence is that `esp_http_server` and its tuning
(`CONFIG_HTTPD_MAX_REQ_HDR_LEN=2048`, added because phone captive-portal probes send
large header sets) are **already in the build**. An always-on management server is a
second `httpd` instance on a different port, not a new dependency.

### What this has to serve

Two clients with different needs:

- **A human with a browser**, who wants to rename a speaker, move it to a new Wi-Fi
  network, or adjust a setting without unmounting it.
- **The master**, which needs to trigger firmware updates on the operator's behalf
  (`add-master-driven-ota`) and must authenticate to do so.

And one client that must keep working unchanged: **the web flasher over USB**, which
is the recovery path when everything else has failed.

## Goals / Non-Goals

**Goals:**

1. No firmware installation succeeds without the node's credential. Configuration
   and reboot are deliberately open: they sit at the trust level the control plane
   already operates at (D3).
2. The credential is never *stored* in a form that is password-equivalent, so a
   recovered flash dump yields nothing usable.
3. A node with no credential configured cannot be given firmware over the network,
   and says so plainly rather than presenting a lock with no key.
4. Losing the credential is recoverable without a soldering iron: USB is the reset
   path.
5. One configuration model, reachable over both USB and HTTP, so the two cannot
   drift.
6. Compromising one node does not compromise the fleet.

**Non-Goals:**

- **Confidentiality.** There is no TLS, so nothing sent to or from this API is
  encrypted — including the credential itself, which Basic sends with each request
  (D1), and the configuration read back, including the Wi-Fi SSID. The protection is
  against an unauthenticated party *changing* anything, not against a party on the LAN
  *observing* it. Adding TLS to a 4 MB part with no room for a certificate bundle is
  not on the table (see `add-master-driven-ota` design D1 for the same constraint).
  This is stated, not hidden.
- **Multiple users or roles.** One credential, one implied user.
- **Rate limiting or lockout on failed authentication.** Noted under Risks as a
  deliberate omission with a cheap partial mitigation.
- **Replacing the USB console.** It stays, unauthenticated, as the physical-access
  recovery path.
- **A rich web UI on the device.** The node serves a JSON API and a minimal form. The
  good operator interface is the master's web UI, which talks to this API.

## Decisions

### D1 — HTTP Basic authentication over the LAN, with a salted hash at rest

**Decision.** Authentication is HTTP Basic: the client sends the credential with each
request, and the node verifies it against a **salted, iterated hash** (PBKDF2) held in
NVS. The plaintext credential is never stored.

**Why not Digest, which an earlier revision of this design chose.** Digest keeps the
credential off the wire, which sounds strictly better, but it forces the server to
store `HA1 = MD5(user:realm:password)` in order to verify a response. That value is
*unsalted* and **password-equivalent for the device**: anyone who reads it out of NVS
authenticates without ever recovering the password. So Digest and "store a salted
hash, never something password-equivalent" are mutually exclusive, and the choice is
which side to protect:

| | in transit | at rest |
|---|---|---|
| **Digest** | credential never sent | HA1 stored, password-equivalent for this node |
| **Basic + salted hash** | credential sent each request | not password-equivalent |

**Resolution: Basic, i.e. protect the at-rest side.** On a WPA2/WPA3 network the air
link is encrypted per-station and the wired segment is switched, so a credential in a
request is exposed to what is already on the LAN — the same LAN whose members can
already reach every node's control port. Against that, a stored value that is
password-equivalent is the more durable problem: it survives in flash, it travels with
a device that is resold or discarded, and it is recoverable from any board someone
picks up. A salted iterated hash makes a recovered NVS dump useless.

This is a LAN-trust judgement, and it is the same one the rest of this project makes
explicitly rather than by accident. It is recorded here so that a future reader can
see it was a decision and not an oversight.

**What follows from it.** Because the node receives the plaintext credential on every
request, it can hash-and-compare with a per-node salt and a work factor, and it can
also verify a credential in order to authorise changing it (D2) — which the Digest
design could not do. The KDF parameters (iteration count, salt length) are enforced by
the node rather than accepted from a client, so a client cannot weaken them.

**Revisit trigger.** If the node ever gains TLS, Basic-over-TLS with this same salted
hash becomes strictly better than either option here, with no change to storage.

### D2 — The credential can be changed over the network, by proving the old one and sending the new one pre-hashed

**Decision.** A credential change is an authenticated request carrying the **current**
credential (which authenticates it, as with any other request) plus the **new
credential already hashed** by the client, with its salt and KDF parameters. The node
verifies the current credential, checks the offered KDF parameters meet its minimum,
and stores the new salt and hash.

**Why this became possible.** An earlier revision restricted credential changes to USB
and the captive portal, because under Digest a change request would have had to carry
the new password in clear — handing a listener the credential through the very API
built to protect it. Basic changes the calculus: the node already receives the current
credential in plaintext on every request, so *that* exposure exists regardless, and the
one thing worth protecting is the **new** credential, which is not yet in use and may
be reused elsewhere. Sending it pre-hashed keeps it off the wire entirely.

**Worked example.** Rotating the credential on a speaker in a wall:

```
POST /api/credential          Authorization: Basic <current credential>
{ "kdf": "pbkdf2-sha256", "iterations": 100000,
  "salt": "b1e4…",  "hash": "77af…" }        ← computed by the client
```

The node authenticates the request with the current credential, confirms
`iterations` is at or above its floor, and replaces the stored triple. The new
credential's plaintext never left the client.

**Why the node enforces KDF parameters rather than trusting them.** A client that
supplied `iterations: 1` would store a hash that is trivially reversible, and nothing
would look wrong. The node is the party that suffers from a weak KDF, so the node sets
the floor.

**Why the plaintext new credential is still rejected.** Accepting either form "for
convenience" would mean the weaker path is the one people use. One way in.

**What stays physical-access-only.** Setting the *first* credential, and resetting a
*forgotten* one, both still require USB or the portal — there is no current credential
to prove in either case. That keeps the recovery story intact (Goal 4).

### D3 — The credential guards firmware, and only firmware

**Decision.** The management server always runs. Reading configuration, writing it,
and rebooting need no credential. Installing firmware — and replacing the credential
itself — do. A node with no credential configured serves the API normally and refuses
every update request, saying specifically that no credential is set rather than
answering with an authentication challenge.

**Why the line is there and not somewhere else.** Ask what a password in front of
"rename this speaker" would actually buy. Anyone who can reach a node's management
port can already reach its control port, where an unauthenticated `ATTACH` lets them
take the speaker over and play whatever they like through it. That is not an
oversight in this project; it is what the control plane is, deliberately, on a
trusted LAN. So authentication on configuration would not close a door — it would
leave the door open and put a lock on the window, while making the legitimate owner
type a password to rename their own speaker.

Firmware is the one verb where the consequence differs in kind rather than degree.
An unauthorised `ATTACH` is an audio nuisance that ends when you unplug it. An
unauthorised firmware install is arbitrary code execution on a device inside the
network, persisting across reboots, on hardware whose recovery is a USB cable and a
ladder. That gap is what a credential is worth typing for.

**What an earlier revision of this design got wrong.** It required a credential for
every configuration write and refused to start the server without one, reasoning
that a node should never be "open until configured". The reasoning was sound about
firmware and wrong about everything else: applied to configuration it produced a rule
where an already-deployed speaker could not be renamed until someone visited it with
a cable — a USB trip, which is the exact cost this whole body of work exists to
delete, incurred to protect an operation that was never protected anyway.

**Consequence.** Already-deployed nodes updated to this firmware have no credential
and stay fully usable and fully configurable; they simply cannot take firmware over
the network until someone sets one. That visit is not an extra trip: those nodes need
a USB flash to get this firmware in the first place, and the credential is set in the
same visit.

**Why the first credential still cannot be set over the open configuration route.**
It is tempting — it would remove the visit entirely — but it would mean anyone who
can reach an unclaimed speaker can claim it, and claiming it is precisely the right
to install firmware on it. The open route therefore rejects the credential field
outright; USB and the captive portal, both of which imply standing next to the
speaker, remain the only way in.

### D3a — A node with no credential boots into its setup portal

**Decision.** A node that has Wi-Fi credentials but no management credential does not
join and go quiet; it opens the captive setup portal, with its current network
pre-filled so only the password needs typing.

**Why.** The case is a speaker upgraded from firmware that predates over-the-air
updates. It has working Wi-Fi and no password, so without this rule it rejoins
silently and becomes exactly the thing this work exists to eliminate: a speaker that
cannot be updated without a cable — and one whose owner has no reason to notice until
the next update, when the ladder comes out. Landing in the portal makes the missing
password impossible to miss and fixable from a phone.

**The cost, stated plainly.** A node in this state does not play until someone
provisions it. That is the trade being made: a silent speaker you can fix from the
sofa, against a working one that needs physical access later. It applies to exactly
one transition, once per speaker.

**Why not run the portal alongside normal operation.** Tempting — the speaker would
keep playing — but the portal is an AP plus a second HTTP server, and the whole reason
the portal and the management server are mutually exclusive is that this device has
RAM for one. It would also be a state with no end: nothing would ever force the
password to be set.

### D4 — The credential is optional, but a weak one is not accepted

**Decision.** A credential is optional: `config_validate()` accepts a configuration
without one, and the portal offers the field as optional. What it does enforce is
that a credential which *is* set meets the node's minimum work factor, and
`auth_set_plain()` enforces a minimum length on the plaintext it is given.

**Why validation still owns the work-factor rule.** `config_save()` funnels every
write through `config_validate()`, so a rule enforced there cannot be bypassed by a
write path added later — a much stronger guarantee than remembering to check in each
caller. The length rule cannot live there, because by validation time the credential
is a hash; it lives where the plaintext is.

**Minimum length rather than a complexity rule.** Because a stolen hash can be
attacked by guessing (D1), length is the property that matters. Complexity rules
produce `Passw0rd!` and protect nothing.

**Why optional is safe here and would not be everywhere.** The credential's only job
is to gate firmware (D3). A node without one has not left a door unlocked — it has
declined to install a door, and the room behind it is empty.

### D5 — One configuration model, two transports

**Decision.** The HTTP API operates on the same `ens_config_t` and the same verbs the
USB console already implements (`get`, `set`, `test`, `reboot`), sharing the
validation and persistence code rather than reimplementing it. `get` never returns
the credential over either transport.

**Why.** Two independently-written configuration surfaces on one device drift, and
the drift shows up as a field that can be set over one and not the other, or
validated differently by each. The console's verbs are already the right vocabulary
and the web flasher already speaks them. Refactoring the console's handlers so the
config logic is transport-independent, and calling it from both, is less code than
writing a second one.

### D6 — Changing Wi-Fi settings over the network must not be able to strand a node

**Decision.** A configuration write that changes the Wi-Fi credentials is applied on
a **confirm-or-revert** basis: the node stores the new credentials as *pending*,
reboots into them, and keeps them only if it reaches the network and receives a
confirmation request. Failing that, it reverts to the previous credentials on the
next boot.

**Why this needs a mechanism and not just care.** "Change the Wi-Fi settings" is the
one management operation that can destroy the channel it arrived on. Get the SSID
slightly wrong over USB and you notice immediately and fix it, because you are
holding the cable. Get it wrong over HTTP and the speaker vanishes from the network —
and the recovery is the USB trip this entire body of work exists to eliminate. A
management API that can permanently strand a device is worse than no management API.

**Why it mirrors the OTA rollback.** This is structurally the same problem as
`add-master-driven-ota` design D7 (new firmware that boots but cannot rejoin the
network must revert automatically), and it should use the same shape and, where
possible, the same code: apply, prove reachability, commit — otherwise revert. Two
subsystems solving the same problem two different ways would be a mistake.

**Alternative considered: refuse Wi-Fi changes over HTTP entirely**, restricting them
to USB and the portal like the password (D2). Rejected because moving a house's
speakers to a new router is a real and reasonable thing to want to do remotely, and
it is precisely the operation whose USB alternative is most painful — every speaker,
one at a time. The confirm-or-revert mechanism is worth its cost here.

### D7 — The master does not store credentials; the operator supplies one per request

**Decision.** The master holds **no** credential store. When an operator triggers an
operation that needs to authenticate to a node — a firmware update, a remote
configuration change — they supply that node's credential as part of the request. The
master uses it for that request and discards it.

**Why not a stored map of node id → credential.** A credential store on the master
turns the master into the single thing worth attacking: one compromise, or one leaked
backup, hands over every speaker at once. That is precisely the property per-node
credentials exist to avoid, and storing them all in one place gives it back. Not
storing them is also less code — no store, no encryption-at-rest question for it, no
"does this leak into an API response or a log line" audit surface, no rotation
bookkeeping.

**The cost this would have had, and why it does not apply.** Supplying a credential
per request would be real friction if the master offered a fleet-wide "update
everything" action — nine speakers, nine passwords. It does not: a firmware update
targets exactly one node by decision (`add-master-driven-ota`, design open question
2), because an update reboots a speaker and that is a per-room decision. One node,
one credential, entered with the request that needs it. There is no multi-node flow
for the no-persistence rule to make awkward.

**What stays true regardless.** Credentials never appear in an API response and never
reach a log line, whether they are held for milliseconds or minutes.

## Risks / Trade-offs

**[The credential crosses the LAN in clear on every request]** → The accepted cost of
choosing at-rest protection over in-transit protection (D1). Bounded by the credential
being per-node, so a captured one unlocks one speaker; and by the LAN already being
the trust boundary for the control plane. The revisit trigger is TLS on the node.

**[A weak credential is guessable]** → Minimum-length enforcement in
`config_validate()` (D4) plus the failed-authentication delay below. The salted,
iterated hash means a *stolen NVS dump* does not shortcut the guess, which is the
property Digest could not offer.

**[The API is authenticated but not confidential]** → Stated as a non-goal, not
papered over. Configuration read back over HTTP, including the Wi-Fi SSID, is visible
on the path. The Wi-Fi *password* is never returned by `get` on either transport,
which removes the worst item from that list.

**[Supplying a credential per request is friction]** → Bounded by there being no
multi-node operation to amplify it (D7): one update targets one node, so the operator
enters one credential for one action they already chose to take.

**[No lockout on repeated failed authentication]** → A brute-force attempt against
the API is unthrottled. Full lockout is rejected as a self-inflicted
denial-of-service (an attacker could lock the operator out of their own speakers),
but a small fixed delay on a failed authentication makes online guessing impractical
while never locking anyone out permanently. Cheap, and worth doing.

**[Already-deployed nodes cannot be updated over the network until visited]** →
Correct behaviour per D3, not a defect, and no longer an extra cost: those nodes need
a USB flash to reach this firmware at all, and the credential is set in that same
visit. They remain fully usable and configurable throughout.

**[Configuration and reboot are open to anyone on the LAN]** → Accepted, and
deliberately consistent with the control plane, which already takes `ATTACH` from
anyone who can reach it. The realistic abuse is renaming a speaker or rebooting it —
recoverable, visible, and no worse than what the existing protocol already permits. A
Wi-Fi change is the one open write with lasting consequence, which is why D6's
confirm-or-revert is not optional. If the project's LAN-trust posture is ever
revisited, it should be revisited for the control plane and this route together, not
for this one alone.

**[A Wi-Fi change over HTTP strands a speaker]** → D6's confirm-or-revert, sharing
its shape with the OTA rollback. This is the risk most worth testing deliberately
rather than reasoning about.

**[Two HTTP servers on one small device]** → The portal and the management server are
separate `httpd` instances. They are never both needed — the portal runs when there
is no network, the management server when there is — so the implementation should
ensure they are never both running rather than budgeting RAM for both at once.

## Migration Plan

1. **Credential storage and validation first** (`config.c/h`, `auth.c`), with the
   console and portal accepting it. At this point nothing is exposed over the network
   yet; the field simply exists and is required.
2. **The management server** (`mgmt.c`), Digest authentication, and the config verbs,
   with the server refusing to start absent a credential (D3).
3. **Confirm-or-revert for Wi-Fi changes** (D6) before the API is used for anything
   real, because it is the safety property that makes remote Wi-Fi changes usable at
   all.
4. **The update endpoint**, at which point `add-master-driven-ota` can be amended to
   drop its UDP command.
5. **The master's authenticating HTTP client**, taking a credential per request
   rather than from a store (D7).

**Deployment note.** Every already-deployed node needs one USB visit to set a
credential (D3). Sequencing matters: set credentials on the existing fleet *before*
relying on the management API for anything, because until a node has one it is
reachable only over USB — and a node that also needs a firmware update at that point
may as well receive both in the same visit.

**Rollback strategy.** The management server is additive and gated on a credential
existing, so backing the change out is removing the server; nothing that previously
worked depends on it. The one irreversible piece is the mandatory-credential
validation (D4) — a node configured by new firmware carries a credential that older
firmware will ignore but not remove, so downgrading is safe.

## Open Questions

1. ~~**How does a credential reach the master?**~~ **Resolved** by D7: it does not —
   the operator supplies it alongside each request, and with updates being one node
   at a time there is no multi-node flow to complicate it.
2. **Does the node need to serve a minimal HTML form of its own**, or is a JSON API
   plus the master's UI enough? A form is a genuinely useful fallback when the master
   is down — which is also exactly when you most need to reconfigure a speaker.
   Leaning yes, but it is not required for anything else in this change.
3. **Should the management port be fixed or configurable?** Configurable matches
   every other port in `ens_config_t`; fixed is one less thing to get wrong. No
   strong view.
4. **What confirms a pending Wi-Fi change (D6)?** The master noticing the node
   reappear is the obvious candidate, but that couples the mechanism to a master
   being present. A node that reaches its previously-known gateway may be sufficient
   and keeps it self-contained.
