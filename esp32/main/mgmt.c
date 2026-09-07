#include "mgmt.h"

#include <string.h>

#include "auth.h"
#include "cfgapi.h"
#include "cJSON.h"
#include "config.h"
#include "esp_http_server.h"
#include "esp_log.h"
#include "esp_system.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "mbedtls/base64.h"
#include "ota.h"

static const char *TAG = "mgmt";

static httpd_handle_t s_srv = NULL;
static uint16_t s_port = 0;

// Longest body we will read. Generous for a config object, small enough that a
// hostile caller cannot make us allocate anything interesting.
#define MGMT_BODY_MAX 2048

// Delay before answering a failed authentication. Not a lockout: locking a client
// out would hand an attacker a way to lock the OPERATOR out of their own speakers,
// which is a worse outcome than slow guessing. A fixed delay makes online guessing
// impractical (a few attempts a second becomes a few a minute) while never denying
// anyone their own device.
#define MGMT_AUTH_FAIL_DELAY_MS 1000

// --- replies ----------------------------------------------------------------

static esp_err_t reply_json(httpd_req_t *req, const char *status, cJSON *body) {
    char *s = cJSON_PrintUnformatted(body);
    cJSON_Delete(body);
    if (!s) return httpd_resp_send_500(req);
    httpd_resp_set_status(req, status);
    httpd_resp_set_type(req, "application/json");
    esp_err_t e = httpd_resp_send(req, s, HTTPD_RESP_USE_STRLEN);
    cJSON_free(s);
    return e;
}

static esp_err_t reply_ok(httpd_req_t *req) {
    cJSON *o = cJSON_CreateObject();
    cJSON_AddTrueToObject(o, "ok");
    return reply_json(req, "200 OK", o);
}

static esp_err_t reply_err(httpd_req_t *req, const char *status, const char *msg) {
    cJSON *o = cJSON_CreateObject();
    cJSON_AddFalseToObject(o, "ok");
    cJSON_AddStringToObject(o, "err", msg ? msg : "error");
    return reply_json(req, status, o);
}

// --- authentication ---------------------------------------------------------

// Gate for the PRIVILEGED verbs — the ones that can put new code on the device, or
// change the credential itself. Verify the request's Basic credentials; on failure
// this sends the response itself (so a handler can simply return) and answers after
// a delay.
//
// Configuration and reboot deliberately do NOT go through here. They sit at exactly
// the trust level the rest of this project already operates at: anyone on the LAN
// can already ATTACH a speaker, retune it, and play whatever they like through it,
// unauthenticated, because that is what the control plane is. A password in front
// of "rename this speaker" would not close that door, it would only make the
// legitimate owner type something. Firmware is the one verb where the consequence
// is different in kind — arbitrary code execution on a device inside the network,
// persisting across reboots — so that is where the line is drawn.
//
// The username is accepted and ignored: there is one credential and one implied
// user, and inventing a username to also get wrong helps nobody. Browsers need
// *something* in the field, so anything is allowed there.
static bool authed(httpd_req_t *req) {
    if (!auth_configured(config_get())) {
        // No credential set: there is nothing to authenticate against, so the
        // privileged verbs do not exist on this node. Say so plainly rather than
        // returning 401 — the operator's next step is a USB visit to set one, not
        // another guess at a password that was never configured.
        // 412, not 409: 409 is what a REFUSAL uses (playing, wrong board, busy), and
        // a caller has to tell "this speaker will not do that right now" apart from
        // "this speaker has no password, go and set one".
        reply_err(req, "412 Precondition Failed",
                  "no management credential on this node — set one over USB "
                  "or the captive portal first");
        return false;
    }

    bool ok = false;
    char *hdr = NULL;
    size_t len = httpd_req_get_hdr_value_len(req, "Authorization");

    if (len > 0 && len < 512 && (hdr = malloc(len + 1)) != NULL &&
        httpd_req_get_hdr_value_str(req, "Authorization", hdr, len + 1) == ESP_OK &&
        strncasecmp(hdr, "Basic ", 6) == 0) {

        unsigned char dec[256];
        size_t dlen = 0;
        if (mbedtls_base64_decode(dec, sizeof dec - 1, &dlen,
                                  (const unsigned char *)hdr + 6, strlen(hdr + 6)) == 0) {
            dec[dlen] = '\0';
            char *colon = strchr((char *)dec, ':');
            if (colon) ok = auth_verify(config_get(), colon + 1, dlen - (size_t)(colon - (char *)dec) - 1);
        }
        // The decoded buffer held the plaintext credential; do not leave it on the
        // stack for whatever runs next.
        memset(dec, 0, sizeof dec);
    }
    if (hdr) { memset(hdr, 0, len); free(hdr); }

    if (!ok) {
        // Never log the presented value, right or wrong — not at debug level, not
        // truncated. A credential in a log is a credential leaked to whoever reads
        // logs, which on this device is anyone with the USB cable this API exists
        // to avoid needing.
        ESP_LOGW(TAG, "auth failed for %s", req->uri);
        vTaskDelay(pdMS_TO_TICKS(MGMT_AUTH_FAIL_DELAY_MS));
        httpd_resp_set_hdr(req, "WWW-Authenticate", "Basic realm=\"ondaire\"");
        reply_err(req, "401 Unauthorized", "authentication required");
    }
    return ok;
}

// --- body reading -----------------------------------------------------------

// Read the whole request body into a NUL-terminated buffer the caller frees.
static char *read_body(httpd_req_t *req) {
    if (req->content_len <= 0 || req->content_len > MGMT_BODY_MAX) return NULL;
    char *buf = malloc(req->content_len + 1);
    if (!buf) return NULL;
    int got = 0;
    while (got < req->content_len) {
        int r = httpd_req_recv(req, buf + got, req->content_len - got);
        if (r <= 0) { free(buf); return NULL; }
        got += r;
    }
    buf[got] = '\0';
    return buf;
}

// --- handlers ---------------------------------------------------------------

static esp_err_t h_get_config(httpd_req_t *req) {
    // Open, like the control plane. Note what it does and does not reveal: the
    // Wi-Fi SSID yes, the Wi-Fi password never, and of the credential only whether
    // one exists (`cred_set`) — which is exactly what a master needs to know before
    // offering a firmware update.
    cJSON *root = cJSON_CreateObject();
    cJSON_AddTrueToObject(root, "ok");
    cJSON_AddItemToObject(root, "cfg", cfgapi_snapshot());
    return reply_json(req, "200 OK", root);
}

static esp_err_t h_post_config(httpd_req_t *req) {
    char *body = read_body(req);
    if (!body) return reply_err(req, "400 Bad Request", "missing or oversized body");

    cJSON *root = cJSON_Parse(body);
    free(body);
    if (!root) return reply_err(req, "400 Bad Request", "invalid json");

    // Accept either {"cfg":{…}} (the console's shape) or a bare {…}, so a caller
    // who has the console's vocabulary in hand does not have to learn a second one.
    cJSON *cfg = cJSON_GetObjectItem(root, "cfg");
    if (!cJSON_IsObject(cfg)) cfg = root;

    const char *reason = NULL;
    bool staged = false;
    bool ok = cfgapi_apply(cfg, CFGAPI_ORIGIN_NETWORK, &staged, &reason);
    cJSON_Delete(root);
    if (!ok) return reply_err(req, "400 Bad Request", reason);
    if (staged) {
        // Say so explicitly. A caller that changed the Wi-Fi and got a bare "ok"
        // would reasonably assume the node had moved networks, and be baffled when
        // it did not — or, worse, stop watching at the moment it should be watching.
        cJSON *o = cJSON_CreateObject();
        cJSON_AddTrueToObject(o, "ok");
        cJSON_AddTrueToObject(o, "wifi_pending");
        cJSON_AddStringToObject(o, "note",
                                "wifi change staged; it is applied at the next reboot "
                                "and reverted automatically if it does not connect");
        return reply_json(req, "200 OK", o);
    }
    return reply_ok(req);
}

static esp_err_t h_reboot(httpd_req_t *req) {
    ESP_LOGW(TAG, "reboot requested over the management API");
    esp_err_t e = reply_ok(req);
    // Answer first: a caller that never learns whether its reboot was accepted has
    // to guess, and guessing wrong means power-cycling a speaker in a ceiling.
    vTaskDelay(pdMS_TO_TICKS(400));
    esp_restart();
    return e;
}

// Credential rotation. Authenticated with the CURRENT credential like any other
// request; the NEW one arrives already hashed, with its salt and iteration count,
// so it never crosses the LAN at all (design D2). A plaintext new credential is
// refused rather than accepted as a convenience.
static esp_err_t h_credential(httpd_req_t *req) {
    if (!authed(req)) return ESP_OK;
    char *body = read_body(req);
    if (!body) return reply_err(req, "400 Bad Request", "missing or oversized body");

    cJSON *root = cJSON_Parse(body);
    free(body);
    if (!root) return reply_err(req, "400 Bad Request", "invalid json");

    esp_err_t rc;
    const cJSON *plain = cJSON_GetObjectItem(root, "cred");
    const cJSON *kdf = cJSON_GetObjectItem(root, "kdf");
    const cJSON *iters = cJSON_GetObjectItem(root, "iterations");
    const cJSON *salt = cJSON_GetObjectItem(root, "salt");
    const cJSON *hash = cJSON_GetObjectItem(root, "hash");

    if (plain != NULL) {
        rc = reply_err(req, "400 Bad Request",
                       "send the new credential pre-hashed (salt + hash), never as plaintext");
    } else if (!cJSON_IsString(kdf) || strcmp(kdf->valuestring, "pbkdf2-sha256") != 0) {
        rc = reply_err(req, "400 Bad Request", "kdf must be \"pbkdf2-sha256\"");
    } else if (!cJSON_IsNumber(iters) || !cJSON_IsString(salt) || !cJSON_IsString(hash)) {
        rc = reply_err(req, "400 Bad Request", "need iterations, salt and hash");
    } else {
        uint8_t sb[16], hb[32];
        const char *reason = NULL;
        ens_config_t *g = config_get();
        if (!auth_hex_decode(salt->valuestring, strlen(salt->valuestring), sb, sizeof sb) ||
            strlen(salt->valuestring) != sizeof sb * 2) {
            rc = reply_err(req, "400 Bad Request", "salt must be 32 hex characters");
        } else if (!auth_hex_decode(hash->valuestring, strlen(hash->valuestring), hb, sizeof hb) ||
                   strlen(hash->valuestring) != sizeof hb * 2) {
            rc = reply_err(req, "400 Bad Request", "hash must be 64 hex characters");
        } else {
            // Snapshot the current credential so a save failure cannot leave the
            // node holding a credential nobody knows.
            uint8_t osalt[16], ohash[32];
            uint32_t oiters = g->cred_iters;
            memcpy(osalt, g->cred_salt, sizeof osalt);
            memcpy(ohash, g->cred_hash, sizeof ohash);

            if (!auth_set_hashed(g, sb, sizeof sb, hb, sizeof hb,
                                 (uint32_t)iters->valuedouble, &reason)) {
                rc = reply_err(req, "400 Bad Request", reason);
            } else if (!config_save()) {
                memcpy(g->cred_salt, osalt, sizeof osalt);
                memcpy(g->cred_hash, ohash, sizeof ohash);
                g->cred_iters = oiters;
                rc = reply_err(req, "500 Internal Server Error", "nvs write failed");
            } else {
                ESP_LOGI(TAG, "management credential rotated");
                rc = reply_ok(req);
            }
        }
    }
    cJSON_Delete(root);
    return rc;
}

// Firmware install. Authenticated — this and credential rotation are the two verbs
// that are, because this is the one that puts new code on the device. Answers
// immediately with accepted or a specific refusal; the transfer runs behind it, and
// progress is watched over STATUS rather than by holding this request open.
static esp_err_t h_update(httpd_req_t *req) {
    if (!authed(req)) return ESP_OK;
    char *body = read_body(req);
    if (!body) return reply_err(req, "400 Bad Request", "missing or oversized body");

    cJSON *root = cJSON_Parse(body);
    free(body);
    if (!root) return reply_err(req, "400 Bad Request", "invalid json");

    const cJSON *url = cJSON_GetObjectItem(root, "url");
    const cJSON *sha = cJSON_GetObjectItem(root, "sha256");
    const cJSON *size = cJSON_GetObjectItem(root, "size");
    const cJSON *board = cJSON_GetObjectItem(root, "board");

    esp_err_t rc;
    ota_order_t order;
    memset(&order, 0, sizeof order);

    if (!cJSON_IsString(url) || !cJSON_IsString(sha) ||
        !cJSON_IsNumber(size) || !cJSON_IsString(board)) {
        rc = reply_err(req, "400 Bad Request", "need url, sha256, size and board");
    } else if (strlen(url->valuestring) >= sizeof order.url) {
        rc = reply_err(req, "400 Bad Request", "url too long");
    } else if (strlen(board->valuestring) >= sizeof order.board) {
        rc = reply_err(req, "400 Bad Request", "board too long");
    } else if (strlen(sha->valuestring) != sizeof order.sha256 * 2 ||
               !auth_hex_decode(sha->valuestring, strlen(sha->valuestring),
                                order.sha256, sizeof order.sha256)) {
        rc = reply_err(req, "400 Bad Request", "sha256 must be 64 hex characters");
    } else if (size->valuedouble <= 0) {
        rc = reply_err(req, "400 Bad Request", "size must be positive");
    } else {
        strncpy(order.url, url->valuestring, sizeof order.url - 1);
        strncpy(order.board, board->valuestring, sizeof order.board - 1);
        order.size = (uint32_t)size->valuedouble;

        ota_fail_t why = OTA_FAIL_NONE;
        cJSON *o = cJSON_CreateObject();
        const char *status = "200 OK";
        switch (ota_begin(&order, &why)) {
        case OTA_ACCEPTED:
            cJSON_AddTrueToObject(o, "ok");
            cJSON_AddStringToObject(o, "state", "accepted");
            break;
        case OTA_ALREADY_RUNNING:
            cJSON_AddTrueToObject(o, "ok");
            cJSON_AddStringToObject(o, "state", "already-running");
            break;
        case OTA_IN_PROGRESS:
            cJSON_AddTrueToObject(o, "ok");
            cJSON_AddStringToObject(o, "state", "in-progress");
            break;
        case OTA_REFUSED:
        default:
            cJSON_AddFalseToObject(o, "ok");
            cJSON_AddStringToObject(o, "state", "refused");
            // A named reason, not a generic failure: "this speaker is playing" tells
            // the operator to try again in a minute, "wrong board" tells them the
            // catalog is wrong, and the two want completely different responses.
            switch (why) {
            case OTA_FAIL_WRONG_BOARD: cJSON_AddStringToObject(o, "err", "image is for a different board"); break;
            case OTA_FAIL_PLAYING:     cJSON_AddStringToObject(o, "err", "node is playing"); break;
            case OTA_FAIL_BUSY:        cJSON_AddStringToObject(o, "err", "another update is already running"); break;
            case OTA_FAIL_NO_SPACE:    cJSON_AddStringToObject(o, "err", "image larger than the update slot"); break;
            default:                   cJSON_AddStringToObject(o, "err", "update could not be started"); break;
            }
            cJSON_AddNumberToObject(o, "reason", (double)why);
            status = "409 Conflict";
            break;
        }
        rc = reply_json(req, status, o);
    }
    cJSON_Delete(root);
    return rc;
}

// --- lifecycle --------------------------------------------------------------

bool mgmt_start(uint16_t port) {
    if (s_srv) return true;

    httpd_config_t cfg = HTTPD_DEFAULT_CONFIG();
    cfg.server_port = port;
    cfg.ctrl_port = port + 1;          // its own control socket, clear of the portal's
    cfg.lru_purge_enable = true;
    cfg.max_uri_handlers = 8;
    cfg.stack_size = 6144;             // PBKDF2 + cJSON on this task's stack
    // Below the control-plane and audio tasks on purpose: a burst of management
    // requests (each costing a PBKDF2) must never be able to starve playout.
    cfg.task_priority = 4;

    if (httpd_start(&s_srv, &cfg) != ESP_OK) {
        ESP_LOGE(TAG, "httpd_start failed on port %u", (unsigned)port);
        s_srv = NULL;
        return false;
    }

    static const httpd_uri_t routes[] = {
        { .uri = "/api/config",     .method = HTTP_GET,  .handler = h_get_config },
        { .uri = "/api/config",     .method = HTTP_POST, .handler = h_post_config },
        { .uri = "/api/reboot",     .method = HTTP_POST, .handler = h_reboot },
        { .uri = "/api/credential", .method = HTTP_POST, .handler = h_credential },
        { .uri = "/api/update",     .method = HTTP_POST, .handler = h_update },
    };
    for (size_t i = 0; i < sizeof routes / sizeof routes[0]; i++)
        httpd_register_uri_handler(s_srv, &routes[i]);

    s_port = port;
    ESP_LOGI(TAG, "management API on :%u (config open; firmware update %s)",
             (unsigned)port,
             auth_configured(config_get()) ? "authenticated"
                                           : "UNAVAILABLE — no credential set");
    return true;
}

void mgmt_stop(void) {
    if (!s_srv) return;
    httpd_stop(s_srv);
    s_srv = NULL;
    s_port = 0;
}

uint16_t mgmt_port(void) { return s_port; }
