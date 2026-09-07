// Host-test stubs for the handful of ESP-IDF symbols config.c and auth.c call.
//
// Everything here is deliberately dumb: NVS reports "not found" for every key so
// config_load() falls back to board defaults and config_save() writes nowhere. The
// firmware logic under test — config_validate() and auth.c — is pure, and the parts
// that are not (persistence, entropy, the SHA accelerator) are exactly the parts a
// host test cannot honestly cover anyway.
#include <stddef.h>
#include <stdint.h>
#include <string.h>

#include "esp_err_stub.h"
#include "nvs.h"

esp_err_t nvs_open(const char *ns, int mode, nvs_handle_t *out) {
    (void)ns; (void)mode; *out = 1; return ESP_OK;
}
esp_err_t nvs_get_u8(nvs_handle_t h, const char *k, uint8_t *v) { (void)h; (void)k; (void)v; return ESP_FAIL; }
esp_err_t nvs_get_i8(nvs_handle_t h, const char *k, int8_t *v) { (void)h; (void)k; (void)v; return ESP_FAIL; }
esp_err_t nvs_get_u16(nvs_handle_t h, const char *k, uint16_t *v) { (void)h; (void)k; (void)v; return ESP_FAIL; }
esp_err_t nvs_get_u32(nvs_handle_t h, const char *k, uint32_t *v) { (void)h; (void)k; (void)v; return ESP_FAIL; }
esp_err_t nvs_get_str(nvs_handle_t h, const char *k, char *v, size_t *len) {
    (void)h; (void)k; (void)v; (void)len; return ESP_FAIL;
}
esp_err_t nvs_get_blob(nvs_handle_t h, const char *k, void *v, size_t *len) {
    (void)h; (void)k; (void)v; (void)len; return ESP_FAIL;
}
esp_err_t nvs_set_u8(nvs_handle_t h, const char *k, uint8_t v) { (void)h; (void)k; (void)v; return ESP_OK; }
esp_err_t nvs_set_i8(nvs_handle_t h, const char *k, int8_t v) { (void)h; (void)k; (void)v; return ESP_OK; }
esp_err_t nvs_set_u16(nvs_handle_t h, const char *k, uint16_t v) { (void)h; (void)k; (void)v; return ESP_OK; }
esp_err_t nvs_set_u32(nvs_handle_t h, const char *k, uint32_t v) { (void)h; (void)k; (void)v; return ESP_OK; }
esp_err_t nvs_set_str(nvs_handle_t h, const char *k, const char *v) { (void)h; (void)k; (void)v; return ESP_OK; }
esp_err_t nvs_set_blob(nvs_handle_t h, const char *k, const void *v, size_t len) {
    (void)h; (void)k; (void)v; (void)len; return ESP_OK;
}
esp_err_t nvs_commit(nvs_handle_t h) { (void)h; return ESP_OK; }
void nvs_close(nvs_handle_t h) { (void)h; }

esp_err_t esp_efuse_mac_get_default(uint8_t *mac) {
    static const uint8_t fake[6] = { 0xac, 0xa7, 0x04, 0xf2, 0xe5, 0xd8 };
    memcpy(mac, fake, sizeof fake);
    return ESP_OK;
}

uint32_t esp_rom_crc32_le(uint32_t crc, const uint8_t *buf, uint32_t len) {
    // Any deterministic mixing function will do — nothing under test depends on it
    // matching the ROM's polynomial, only on being stable within a run.
    for (uint32_t i = 0; i < len; i++) crc = (crc * 16777619u) ^ buf[i];
    return crc;
}

// Counter-based, so successive calls differ: the salt-uniqueness test needs the
// generator to advance, and real entropy would make the test's claim luck-based.
void esp_fill_random(void *buf, size_t len) {
    static uint32_t ctr = 0x12345678u;
    uint8_t *p = (uint8_t *)buf;
    for (size_t i = 0; i < len; i++) {
        ctr = ctr * 1103515245u + 12345u;
        p[i] = (uint8_t)(ctr >> 16);
    }
}
