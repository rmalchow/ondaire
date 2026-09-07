#include "auth.h"

#include <string.h>

#include "esp_log.h"
#include "esp_random.h"
#include "mbedtls/pkcs5.h"

static const char *TAG = "auth";

bool auth_configured(const ens_config_t *c) {
    // The iteration count doubles as the "configured" flag: a stored credential
    // always has one, and it is the field a client cannot forge into existence by
    // accident (a zeroed NVS reads back 0).
    return c != NULL && c->cred_iters > 0;
}

// PBKDF2-SHA256 into out[32]. mbedtls' one-shot form picks up the ESP32's hardware
// SHA accelerator, so this costs a bounded chunk of CPU rather than being unusable.
static bool kdf(const char *plain, size_t len, const uint8_t *salt, size_t salt_len,
                uint32_t iters, uint8_t out[32]) {
    int rc = mbedtls_pkcs5_pbkdf2_hmac_ext(MBEDTLS_MD_SHA256,
                                           (const unsigned char *)plain, len,
                                           salt, salt_len, iters, 32, out);
    if (rc != 0) ESP_LOGE(TAG, "pbkdf2 failed: -0x%04x", -rc);
    return rc == 0;
}

bool auth_verify(const ens_config_t *c, const char *presented, size_t len) {
    if (!auth_configured(c) || presented == NULL) return false;

    uint8_t got[32];
    if (!kdf(presented, len, c->cred_salt, sizeof c->cred_salt, c->cred_iters, got))
        return false;

    // Constant time: never let the response time say how much of the hash matched.
    uint8_t diff = 0;
    for (size_t i = 0; i < sizeof got; i++) diff |= (uint8_t)(got[i] ^ c->cred_hash[i]);
    return diff == 0;
}

bool auth_set_plain(ens_config_t *c, const char *plain, const char **reason) {
    size_t len = plain ? strlen(plain) : 0;
    if (len < ONDAIRE_CRED_MIN_LEN) {
        *reason = "management credential must be at least 12 characters";
        return false;
    }
    uint8_t salt[sizeof c->cred_salt];
    esp_fill_random(salt, sizeof salt);

    uint8_t hash[sizeof c->cred_hash];
    if (!kdf(plain, len, salt, sizeof salt, ONDAIRE_KDF_ITERS, hash)) {
        *reason = "hashing the credential failed";
        return false;
    }
    memcpy(c->cred_salt, salt, sizeof salt);
    memcpy(c->cred_hash, hash, sizeof hash);
    c->cred_iters = ONDAIRE_KDF_ITERS;
    return true;
}

bool auth_set_hashed(ens_config_t *c, const uint8_t *salt, size_t salt_len,
                     const uint8_t *hash, size_t hash_len, uint32_t iters,
                     const char **reason) {
    if (salt_len != sizeof c->cred_salt) { *reason = "salt must be 16 bytes"; return false; }
    if (hash_len != sizeof c->cred_hash) { *reason = "hash must be 32 bytes"; return false; }
    if (iters < ONDAIRE_KDF_MIN_ITERS) {
        *reason = "iterations below this node's minimum";
        return false;
    }
    memcpy(c->cred_salt, salt, salt_len);
    memcpy(c->cred_hash, hash, hash_len);
    c->cred_iters = iters;
    return true;
}

static int hexval(char ch) {
    if (ch >= '0' && ch <= '9') return ch - '0';
    if (ch >= 'a' && ch <= 'f') return ch - 'a' + 10;
    if (ch >= 'A' && ch <= 'F') return ch - 'A' + 10;
    return -1;
}

bool auth_hex_decode(const char *hex, size_t len, uint8_t *out, size_t out_cap) {
    if (hex == NULL || (len & 1) || len / 2 > out_cap) return false;
    for (size_t i = 0; i < len; i += 2) {
        int hi = hexval(hex[i]), lo = hexval(hex[i + 1]);
        if (hi < 0 || lo < 0) return false;
        out[i / 2] = (uint8_t)((hi << 4) | lo);
    }
    return true;
}
