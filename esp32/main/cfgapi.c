#include "cfgapi.h"

#include <string.h>

#include "auth.h"
#include "config.h"

// --- typed field extraction (moved here from console.c, unchanged) ----------
static void set_str(const cJSON *o, const char *k, char *dst, size_t cap) {
    cJSON *v = cJSON_GetObjectItem(o, k);
    if (cJSON_IsString(v)) { strncpy(dst, v->valuestring, cap - 1); dst[cap - 1] = '\0'; }
}
static void set_u8(const cJSON *o, const char *k, uint8_t *dst) {
    cJSON *v = cJSON_GetObjectItem(o, k);
    if (cJSON_IsNumber(v)) *dst = (uint8_t)v->valueint;
}
static void set_i8(const cJSON *o, const char *k, int8_t *dst) {
    cJSON *v = cJSON_GetObjectItem(o, k);
    if (cJSON_IsNumber(v)) *dst = (int8_t)v->valueint;
}
static void set_u16(const cJSON *o, const char *k, uint16_t *dst) {
    cJSON *v = cJSON_GetObjectItem(o, k);
    if (cJSON_IsNumber(v)) *dst = (uint16_t)v->valueint;
}

cJSON *cfgapi_snapshot(void) {
    ens_config_t *g = config_get();
    char idhex[33]; config_node_id_hex(idhex);
    cJSON *c = cJSON_CreateObject();
    if (!c) return NULL;
    cJSON_AddStringToObject(c, "id", idhex);
    cJSON_AddStringToObject(c, "name", g->name);
    cJSON_AddStringToObject(c, "wifi_ssid", g->wifi_ssid);
    cJSON_AddBoolToObject(c, "wifi_set", g->wifi_pass[0] != '\0');   // never echo the password
    // Whether a management credential exists — never the salt, hash or iteration
    // count. Those are not the credential, but publishing them hands an attacker a
    // free offline guessing target, and no caller needs them.
    cJSON_AddBoolToObject(c, "cred_set", auth_configured(g));
    cJSON_AddNumberToObject(c, "i2s_bclk", g->i2s_bclk);
    cJSON_AddNumberToObject(c, "i2s_lrck", g->i2s_lrck);
    cJSON_AddNumberToObject(c, "i2s_dout", g->i2s_dout);
    cJSON_AddNumberToObject(c, "i2s_mclk", g->i2s_mclk);
    cJSON_AddNumberToObject(c, "enc_a", g->enc_a);
    cJSON_AddNumberToObject(c, "enc_b", g->enc_b);
    cJSON_AddNumberToObject(c, "enc_sw", g->enc_sw);
    cJSON_AddNumberToObject(c, "led", g->led);
    cJSON_AddNumberToObject(c, "amp_en", g->amp_en);
    cJSON_AddNumberToObject(c, "dac_en", g->dac_en);
    cJSON_AddNumberToObject(c, "i2c_sda", g->i2c_sda);
    cJSON_AddNumberToObject(c, "i2c_scl", g->i2c_scl);
    cJSON_AddNumberToObject(c, "dac", g->dac);
    cJSON_AddNumberToObject(c, "codec", g->codec_pref);
    cJSON_AddNumberToObject(c, "buffer_ms", g->buffer_ms);
    cJSON_AddNumberToObject(c, "control_port", g->control_port);
    cJSON_AddNumberToObject(c, "mgmt_port", g->mgmt_port);
    cJSON_AddNumberToObject(c, "vol", g->vol);
    cJSON_AddNumberToObject(c, "min_rssi", g->min_rssi);
    cJSON_AddNumberToObject(c, "disc_mode", g->disc_mode);
    cJSON_AddStringToObject(c, "master_ip", g->master_ip);
    cJSON_AddNumberToObject(c, "source_port", g->source_port);
    cJSON_AddNumberToObject(c, "stream_port", g->stream_port);
    return c;
}

bool cfgapi_apply(const cJSON *c, cfgapi_origin_t origin, bool *wifi_staged,
                  const char **reason) {
    if (wifi_staged) *wifi_staged = false;
    if (!cJSON_IsObject(c)) { *reason = "missing cfg"; return false; }
    ens_config_t *g = config_get();

    set_str(c, "name", g->name, sizeof g->name);

    // Wi-Fi credentials are the one setting that can destroy the channel the change
    // arrived on. Over USB that is harmless — you are holding the cable and see it
    // fail — so they are applied directly. Over the network they are STAGED: the
    // node keeps running on the credentials that work, tries the new ones at the
    // next boot, and reverts if they do not get it onto the network (design D6).
    char ssid[sizeof g->wifi_ssid], pass[sizeof g->wifi_pass];
    bool want_ssid = false, want_pass = false;
    if (origin == CFGAPI_ORIGIN_LOCAL) {
        set_str(c, "wifi_ssid", g->wifi_ssid, sizeof g->wifi_ssid);
        set_str(c, "wifi_pass", g->wifi_pass, sizeof g->wifi_pass);
    } else {
        // Start from the live pair so changing only the passphrase keeps the SSID,
        // and vice versa — a staged pair is applied wholesale, so a half-filled one
        // would be a different network than the caller asked for.
        strncpy(ssid, g->wifi_ssid, sizeof ssid - 1); ssid[sizeof ssid - 1] = '\0';
        strncpy(pass, g->wifi_pass, sizeof pass - 1); pass[sizeof pass - 1] = '\0';
        cJSON *v = cJSON_GetObjectItem((cJSON *)c, "wifi_ssid");
        if (cJSON_IsString(v)) { want_ssid = true; set_str(c, "wifi_ssid", ssid, sizeof ssid); }
        v = cJSON_GetObjectItem((cJSON *)c, "wifi_pass");
        if (cJSON_IsString(v)) { want_pass = true; set_str(c, "wifi_pass", pass, sizeof pass); }
    }
    set_u8(c, "i2s_bclk", &g->i2s_bclk);
    set_u8(c, "i2s_lrck", &g->i2s_lrck);
    set_u8(c, "i2s_dout", &g->i2s_dout);
    set_i8(c, "i2s_mclk", &g->i2s_mclk);
    set_u8(c, "enc_a", &g->enc_a);
    set_u8(c, "enc_b", &g->enc_b);
    set_u8(c, "enc_sw", &g->enc_sw);
    set_i8(c, "led", &g->led);
    set_i8(c, "amp_en", &g->amp_en);
    set_i8(c, "dac_en", &g->dac_en);
    set_i8(c, "i2c_sda", &g->i2c_sda);
    set_i8(c, "i2c_scl", &g->i2c_scl);
    set_u8(c, "dac", &g->dac);
    set_u8(c, "codec", &g->codec_pref);
    set_u16(c, "buffer_ms", &g->buffer_ms);
    set_u16(c, "control_port", &g->control_port);
    set_u16(c, "mgmt_port", &g->mgmt_port);
    set_u8(c, "vol", &g->vol);
    set_i8(c, "min_rssi", &g->min_rssi);
    set_u8(c, "disc_mode", &g->disc_mode);
    set_str(c, "master_ip", g->master_ip, sizeof g->master_ip);
    set_u16(c, "source_port", &g->source_port);
    set_u16(c, "stream_port", &g->stream_port);

    // The management credential is the one field whose handling depends on how the
    // request arrived. Over USB it may be sent as plaintext and is hashed here —
    // that transport implies physical access, and it is the only path that can set
    // a first credential or replace a forgotten one. Over the network it is refused
    // outright, even though a caller has already authenticated: accepting plaintext
    // "for convenience" would make the weaker path the one people use (design D2).
    cJSON *cred = cJSON_GetObjectItem((cJSON *)c, "cred");
    if (cred != NULL) {
        if (origin != CFGAPI_ORIGIN_LOCAL) {
            *reason = "set the credential through its own route, pre-hashed";
            return false;
        }
        if (!cJSON_IsString(cred)) { *reason = "cred must be a string"; return false; }
        if (!auth_set_plain(g, cred->valuestring, reason)) return false;
    }

    if (!config_validate(g, reason)) return false;
    if (!config_save()) { *reason = "nvs write failed"; return false; }

    // Staged last, and only once everything else has persisted: a staged pair that
    // outlived a failed save would be tried at the next boot for a change the caller
    // was told had failed.
    if (want_ssid || want_pass) {
        if (!config_wifi_stage(ssid, pass)) { *reason = "nvs write failed"; return false; }
        if (wifi_staged) *wifi_staged = true;
    }
    return true;
}
