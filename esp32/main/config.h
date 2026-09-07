// config.h — persistent node configuration (NVS namespace "ondaire"). Every
// field has a board default (boards/board.h) so an unprovisioned board still
// boots; the USB JSON console (console.c) overwrites them. See docs/developer/esp32.md §5.
#pragma once
#include <stdbool.h>
#include <stdint.h>

typedef struct {
    uint8_t  node_id[16];      // immutable, minted on first boot; mDNS `id`

    char     wifi_ssid[33];
    char     wifi_pass[64];

    // PENDING Wi-Fi credentials, staged by a change that arrived over the network
    // (design D6). Never applied in place of the live pair until the node has proved
    // it can reach the network with them, because "change the Wi-Fi settings" is the
    // one management operation that can destroy the channel it arrived on: get the
    // SSID slightly wrong over USB and you notice while holding the cable; get it
    // wrong over HTTP and the speaker vanishes, and the recovery is the trip this
    // whole API exists to delete. Empty ssid == nothing pending.
    char     wifi_ssid_pending[33];
    char     wifi_pass_pending[64];

    char     name[33];         // friendly label (logs / mDNS instance)

    // I2S pins to the DAC. mclk = -1 means MCLK-less (PCM5102A).
    uint8_t  i2s_bclk, i2s_lrck, i2s_dout;
    int8_t   i2s_mclk;

    // Rotary encoder pins.
    uint8_t  enc_a, enc_b, enc_sw;
    int8_t   led;              // status LED, -1 if none
    int8_t   amp_en;           // separate class-D amp un-mute pin (HIGH=on, idle-gated), -1 if none
    int8_t   dac_en;           // I2C DAC/amp hard-enable the driver owns (held on), -1 if none
    int8_t   i2c_sda, i2c_scl; // control-I2C pins for an I2C DAC/amp, -1 if none

    uint8_t  dac;              // 0=PCM510x/MAX98357 (sw gain) 1=PCM5122 2=TAS58xx 3=MA12070P
    uint8_t  codec_pref;       // advertised codec pref: 0 = opus, 1 = pcm
    uint16_t buffer_ms;        // playout lead default (master overrides via ATTACH)
    uint16_t control_port;     // CONTROL_PORT advertised over mDNS
    uint16_t mgmt_port;        // management HTTP API (mgmt.c); advertised as mDNS `mgmt`
    uint8_t  vol;              // last volume 0..100, restored on boot

    // Roaming trigger: when the CONNECTED AP's averaged RSSI falls below this
    // (dBm, negative), look for a better AP on the same SSID. 0 = disabled.
    // This is NOT wifi_config_t.threshold.rssi — that one is an ASSOCIATION
    // floor and would refuse to connect at all below it, stranding a far-room
    // speaker whose only AP is weak. This value only triggers a scan; the node
    // stays put unless it finds something meaningfully better.
    int8_t   min_rssi;

    // Fixed-master bench fallback (disc_mode=1): self-attach with no master
    // driving us. disc_mode=0 (default) = wait for ATTACH (mDNS-discovered).
    uint8_t  disc_mode;
    char     master_ip[16];
    uint16_t source_port;
    uint16_t stream_port;

    // Management credential (add-node-management-api). Stored ONLY as a per-node
    // random salt + PBKDF2-SHA256 hash + the iteration count used, so a recovered
    // flash dump holds nothing presentable — see auth.h. cred_iters == 0 means no
    // credential is configured, and a node in that state runs no management server
    // at all (design D3). The plaintext is never held here, never persisted, and
    // never returned by any `get`.
    uint8_t  cred_salt[16];
    uint8_t  cred_hash[32];
    uint32_t cred_iters;

    bool     has_apll;         // board capability (queue=1 servo); not persisted
} ens_config_t;

// Load config from NVS, filling missing keys from board defaults and minting a
// node_id on first boot. Returns the shared in-RAM config (also via config_get).
ens_config_t *config_load(void);

// Pointer to the shared in-RAM config.
ens_config_t *config_get(void);

// Validate (pin ranges, no pin collisions, sane ports). false + reason on error.
bool config_validate(const ens_config_t *c, const char **reason);

// Persist the in-RAM config to NVS (after validation). Returns false on error.
bool config_save(void);

// Hex-encode node_id into out (>=33 bytes) -> 32 hex chars + NUL.
void config_node_id_hex(char out[33]);

// --- pending Wi-Fi credentials (confirm-or-revert, design D6) ---------------

// True when a network-originated Wi-Fi change is staged and untried.
bool config_wifi_pending(void);

// Stage new credentials without touching the live pair. Persists immediately: the
// point is to survive the reboot that applies them.
bool config_wifi_stage(const char *ssid, const char *pass);

// Promote the staged pair to live and clear the staging slots. Called only once the
// node has proved it can reach the network with them.
bool config_wifi_commit(void);

// Discard the staged pair, leaving the live one untouched.
bool config_wifi_discard(void);
