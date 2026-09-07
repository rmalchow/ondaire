// mgmt.h — the node's authenticated management HTTP server.
//
// A second `esp_http_server` instance, separate from the captive portal's, started
// once the node has an IP. It exists so a speaker screwed to a shelf can be
// reconfigured, rebooted and updated without a USB cable — the trip this whole body
// of work exists to delete.
//
// Two properties are load-bearing:
//
//   1. **No credential, no server.** A node with none does not start this at all
//      (design D3). The surface does not exist rather than existing unauthenticated,
//      so there is no window — not at first boot, not for a node whose owner never
//      got around to setting one — in which anyone on the LAN can reprogram a
//      speaker. Every already-deployed node is in exactly this state and will stay
//      there until someone visits it over USB.
//
//   2. **Never alongside the portal.** The portal runs when there is no network and
//      this runs when there is, so the two are mutually exclusive by construction in
//      app_main.c — which means RAM is budgeted for one httpd instance, not two.
//
// There is no TLS: authentication protects against an unauthenticated party
// *changing* anything, not against a party on the LAN *observing* it. That is a
// stated non-goal, not an oversight — see the change's design D1.
#pragma once
#include <stdbool.h>
#include <stdint.h>

// Start the server on `port`. Returns false, having started nothing, when the node
// has no management credential configured. Safe to call twice (the second is a no-op).
bool mgmt_start(uint16_t port);

// Stop the server if running.
void mgmt_stop(void);

// The port the server is listening on, or 0 when it is not running. mdns_adv.c
// advertises this so a master can find the management API without probing.
uint16_t mgmt_port(void);
