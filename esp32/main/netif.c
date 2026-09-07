#include "netif.h"
#include "config.h"

#include <stdio.h>
#include <string.h>
#include "esp_log.h"
#include "esp_event.h"
#include "esp_netif.h"
#include "esp_wifi.h"
#include "freertos/FreeRTOS.h"
#include "freertos/event_groups.h"

static const char *TAG = "wifi";
static EventGroupHandle_t s_eg;
static bool s_no_reconnect;   // set once we give up on STA and hand off to the portal
static int8_t s_min_rssi;     // roaming trigger, dBm (0 = disabled)

// esp_wifi_set_rssi_threshold() is ONE-SHOT by documented design: after it posts
// WIFI_EVENT_STA_BSS_RSSI_LOW it must be called again to get another. Forgetting
// that yields a feature that works exactly once per boot and then silently stops,
// which no short test would catch — so arming lives in one function that both the
// connect path and the event handler call.
static void arm_rssi_threshold(void) {
    if (!s_min_rssi) return;                       // roaming disabled
    esp_err_t e = esp_wifi_set_rssi_threshold(s_min_rssi);
    if (e != ESP_OK) ESP_LOGW(TAG, "rssi threshold arm failed: %s", esp_err_to_name(e));
}
#define BIT_GOT_IP BIT0

void netif_wifi_suppress_reconnect(void) { s_no_reconnect = true; }

static void on_wifi(void *arg, esp_event_base_t base, int32_t id, void *data) {
    (void)arg;
    if (base == WIFI_EVENT && id == WIFI_EVENT_STA_START) {
        if (!s_no_reconnect) esp_wifi_connect();
    } else if (base == WIFI_EVENT && id == WIFI_EVENT_STA_DISCONNECTED) {
        xEventGroupClearBits(s_eg, BIT_GOT_IP);
        // reason codes (esp_wifi_types.h): 15=4WAY_HANDSHAKE_TIMEOUT (bad PSK),
        // 2=AUTH_EXPIRE, 201=NO_AP_FOUND, 205=CONNECTION_FAIL, 5=ASSOC_TOOMANY.
        wifi_event_sta_disconnected_t *d = (wifi_event_sta_disconnected_t *)data;
        if (s_no_reconnect) return;   // portal owns the radio now
        ESP_LOGW(TAG, "disconnected (reason=%d); retrying", d ? d->reason : -1);
        esp_wifi_connect();
    } else if (base == WIFI_EVENT && id == WIFI_EVENT_STA_CONNECTED) {
        arm_rssi_threshold();
    } else if (base == WIFI_EVENT && id == WIFI_EVENT_STA_BSS_RSSI_LOW) {
        // Observation only for now: the scan-and-decide half is a separate step,
        // so that the event and the re-arm can be verified on real hardware before
        // anything acts on them. A weak signal is NOT by itself a reason to leave —
        // for a far-room speaker the weak AP may be the only one in range.
        wifi_event_bss_rssi_low_t *d = (wifi_event_bss_rssi_low_t *)data;
        ESP_LOGI(TAG, "rssi below %d dBm (now %ld) — roaming scan not enabled yet",
                 (int)s_min_rssi, d ? (long)d->rssi : 0L);
        arm_rssi_threshold();   // one-shot: re-arm or this never fires again
    } else if (base == IP_EVENT && id == IP_EVENT_STA_GOT_IP) {
        ip_event_got_ip_t *e = (ip_event_got_ip_t *)data;
        ESP_LOGI(TAG, "got ip " IPSTR, IP2STR(&e->ip_info.ip));
        xEventGroupSetBits(s_eg, BIT_GOT_IP);
    }
}

// Build and install the station config for one SSID/passphrase. Shared by the
// initial bring-up and by netif_wifi_switch(), so the scan and roaming settings
// cannot drift between "the credentials we booted with" and "the credentials we
// fell back to" — a difference that would only ever show up as one of the two
// behaving mysteriously worse.
static void apply_sta_config(const char *ssid, const char *pass) {
    wifi_config_t wc;
    memset(&wc, 0, sizeof wc);
    strncpy((char *)wc.sta.ssid, ssid, sizeof wc.sta.ssid - 1);
    strncpy((char *)wc.sta.password, pass, sizeof wc.sta.password - 1);
    wc.sta.threshold.authmode = WIFI_AUTH_OPEN;   // accept whatever the AP offers
    // With several APs sharing the SSID, the default fast scan stops at the first
    // answer — usually the AP we just left — so a disconnect boomerangs us straight
    // back instead of moving us to the nearer one. Survey every channel, then pick
    // the strongest. No AP-side support needed.
    wc.sta.scan_method = WIFI_ALL_CHANNEL_SCAN;
    wc.sta.sort_method = WIFI_CONNECT_AP_BY_SIGNAL;
    wc.sta.rm_enabled = 1;    // 802.11k/v roaming assistance where the AP offers it;
    wc.sta.btm_enabled = 1;   // some of our APs don't, hence the scan change above.
    esp_wifi_set_config(WIFI_IF_STA, &wc);
}

bool netif_wifi_start(const char *ssid, const char *pass) {
    s_eg = xEventGroupCreate();
    if (esp_netif_init() != ESP_OK) return false;
    if (esp_event_loop_create_default() != ESP_OK) return false;
    esp_netif_t *sta = esp_netif_create_default_wifi_sta();

    // DHCP hostname. Without this every node sends ESP-IDF's default, so a router's
    // lease table lists a houseful of speakers as nine identical "espressif" entries
    // and the only way to tell which is which is by MAC. It is set to the SAME
    // ondaire-<hex4> the mDNS advert uses, so the device has one name wherever you
    // meet it — and it is derived from the node id, so it is stable across reflashes
    // and unique per board. Must be set BEFORE the DHCP client starts, i.e. before
    // we connect.
    if (sta) {
        char idhex[33];
        config_node_id_hex(idhex);
        char host[32];
        snprintf(host, sizeof host, "ondaire-%c%c%c%c", idhex[0], idhex[1], idhex[2], idhex[3]);
        esp_err_t e = esp_netif_set_hostname(sta, host);
        if (e != ESP_OK) ESP_LOGW(TAG, "could not set the DHCP hostname: %s", esp_err_to_name(e));
        else ESP_LOGI(TAG, "dhcp hostname \"%s\"", host);
    }

    wifi_init_config_t cfg = WIFI_INIT_CONFIG_DEFAULT();
    if (esp_wifi_init(&cfg) != ESP_OK) return false;
    esp_event_handler_instance_register(WIFI_EVENT, ESP_EVENT_ANY_ID, on_wifi, NULL, NULL);
    esp_event_handler_instance_register(IP_EVENT, IP_EVENT_STA_GOT_IP, on_wifi, NULL, NULL);

    esp_wifi_set_mode(WIFI_MODE_STA);
    apply_sta_config(ssid, pass);
    if (esp_wifi_start() != ESP_OK) return false;
    esp_wifi_set_ps(WIFI_PS_NONE);   // low latency for the audio stream
    s_min_rssi = config_get()->min_rssi;
    if (s_min_rssi)
        ESP_LOGI(TAG, "roaming trigger armed at %d dBm", (int)s_min_rssi);
    ESP_LOGI(TAG, "connecting to \"%s\"", ssid);
    return true;
}

// Re-point the station at different credentials without tearing the stack down.
// Used by the confirm-or-revert path: a pending Wi-Fi change that failed has to fall
// back to the credentials that were working, and re-running netif_wifi_start() would
// re-init a Wi-Fi stack that is already up.
bool netif_wifi_switch(const char *ssid, const char *pass) {
    if (!s_eg) return false;
    xEventGroupClearBits(s_eg, BIT_GOT_IP);
    esp_wifi_disconnect();          // the auto-reconnect handler picks up the new
    apply_sta_config(ssid, pass);   // config; no need to call connect() ourselves
    ESP_LOGI(TAG, "switching to \"%s\"", ssid);
    return esp_wifi_connect() == ESP_OK;
}

bool netif_wait_ip(int timeout_ms) {
    if (!s_eg) return false;
    TickType_t to = timeout_ms < 0 ? portMAX_DELAY : pdMS_TO_TICKS(timeout_ms);
    EventBits_t b = xEventGroupWaitBits(s_eg, BIT_GOT_IP, pdFALSE, pdTRUE, to);
    return (b & BIT_GOT_IP) != 0;
}

bool netif_has_ip(void) {
    return s_eg && (xEventGroupGetBits(s_eg) & BIT_GOT_IP);
}

int8_t netif_rssi(void) {
    wifi_ap_record_t ap;
    if (esp_wifi_sta_get_ap_info(&ap) != ESP_OK) return 0;   // not associated
    return ap.rssi;
}
