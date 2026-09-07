// auth.h — the node's management credential: how it is hashed, stored and verified.
//
// The credential guards the management HTTP server (mgmt.c). It is NEVER stored in
// plaintext and never in a form that authenticates without guessing it: what NVS
// holds is a per-node random salt, a PBKDF2-SHA256 hash, and the iteration count
// used — so a recovered flash dump yields nothing presentable. See
// openspec/changes/add-node-management-api design D1.
//
// Two ways in, deliberately different:
//   auth_set_plain()  takes a plaintext credential and hashes it here. Used by the
//                     USB console and the captive portal, both of which imply
//                     physical access. Enforces the minimum length.
//   auth_set_hashed() takes a salt + hash + iteration count computed by the CLIENT.
//                     Used by the network rotation route, so a new credential never
//                     crosses the LAN. Enforces the minimum iteration count — the
//                     node is the party a weak KDF harms, so the node sets the floor
//                     rather than trusting the client (design D2).
#pragma once
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#include "config.h"

// Minimum credential length. Length, not a complexity rule: a stolen NVS dump can
// only be attacked by guessing, and "at least one digit and one capital" produces
// Passw0rd! and protects nothing (design D4).
//
// Eight, not twelve. Twelve is the right floor for a secret that guards something
// reachable from the internet and attackable at machine speed; this one guards
// firmware installation on a LAN, behind a per-attempt delay, with the stored form
// salted and iterated so a flash dump buys no shortcut. Against that, a longer
// minimum mostly buys the thing every speaker sharing one password — which is a
// worse outcome than eight characters that differ per node.
#define ONDAIRE_CRED_MIN_LEN 8

// Iteration floor the node accepts, and what it uses when hashing a plaintext here.
// A client offering fewer is refused: it would store a hash that is cheap to reverse,
// and nothing about the node would look wrong afterwards.
//
// 20k rather than 50k. The cost is paid on a 240 MHz Xtensa, in the foreground, on
// every authenticated request and on every save from the setup portal — where it
// showed up as a Save button that sat dead for seconds. Iteration count buys time
// against someone brute-forcing a stolen flash dump, and 20k still multiplies that
// work by twenty thousand; against it, a portal that feels broken is a real cost
// paid by the person who owns the speaker, every time. The properties that matter
// most here are unchanged: per-node salt, no password-equivalent stored, and a
// per-attempt delay that makes online guessing hopeless regardless of the KDF.
#define ONDAIRE_KDF_MIN_ITERS 10000
#define ONDAIRE_KDF_ITERS     20000

// True when this node has a management credential configured. A node without one
// runs no management server at all (design D3), so this gates the whole surface.
bool auth_configured(const ens_config_t *c);

// Verify a presented plaintext credential against the stored salt+hash. Runs the
// same KDF the stored hash was made with and compares in constant time. False when
// no credential is configured — an unconfigured node authenticates nobody.
bool auth_verify(const ens_config_t *c, const char *presented, size_t len);

// Hash `plain` with a freshly generated random salt and store it in `c`. Rejects a
// credential shorter than ONDAIRE_CRED_MIN_LEN, naming the requirement in *reason.
// Does NOT persist — the caller saves the config.
bool auth_set_plain(ens_config_t *c, const char *plain, const char **reason);

// Store a client-computed salt+hash (network rotation, design D2). Rejects an
// iteration count below the node's floor. Does NOT persist.
bool auth_set_hashed(ens_config_t *c, const uint8_t *salt, size_t salt_len,
                     const uint8_t *hash, size_t hash_len, uint32_t iters,
                     const char **reason);

// Decode `len` hex chars into `out` (len/2 bytes). False on odd length, a
// non-hex character, or more bytes than `out_cap`.
bool auth_hex_decode(const char *hex, size_t len, uint8_t *out, size_t out_cap);
