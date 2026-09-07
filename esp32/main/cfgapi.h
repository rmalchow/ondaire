// cfgapi.h — the node's configuration verbs, independent of how they arrived.
//
// There are two transports onto the same `ens_config_t`: the USB JSON console
// (console.c) and the management HTTP server (mgmt.c). They MUST NOT each carry
// their own copy of "which fields exist, how they are named, what is allowed" —
// two independently-written configuration surfaces on one device drift, and the
// drift shows up as a field settable over one and not the other, or validated
// differently by each (design D5). So the logic lives here and both call it.
//
// The one thing that legitimately differs between the two is what may be done with
// the management credential, which is why `cfgapi_origin_t` exists rather than a
// second apply function.
#pragma once
#include <stdbool.h>

#include "cJSON.h"

typedef enum {
    // Physical access: the USB console. May set the management credential as
    // plaintext, because reaching this transport means holding the board — and it
    // is the only way to set a first credential or replace a forgotten one.
    CFGAPI_ORIGIN_LOCAL,
    // The LAN: the management HTTP server. May NOT set a credential at all; the
    // credential has its own route, which takes it pre-hashed so it never crosses
    // the network (design D2).
    CFGAPI_ORIGIN_NETWORK,
} cfgapi_origin_t;

// Build the configuration as a cJSON object — the same shape over both transports.
// Never includes the Wi-Fi password or anything from which the management
// credential could be recovered; reports only whether each is set. Caller owns the
// returned object (cJSON_Delete).
cJSON *cfgapi_snapshot(void);

// Apply the fields present in `cfg` to the live configuration, validate, and
// persist. Fields absent from `cfg` are left alone. On failure nothing is saved and
// *reason names why — but note the in-RAM config may already carry the rejected
// values, exactly as the console has always behaved: the next successful write
// rewrites them, and a reboot reloads NVS.
// `wifi_staged`, when non-NULL, reports whether the write STAGED a Wi-Fi change
// rather than applying it — the caller needs to tell its client that the change
// takes effect on the next reboot, and may be reverted if it does not work.
bool cfgapi_apply(const cJSON *cfg, cfgapi_origin_t origin, bool *wifi_staged,
                  const char **reason);
