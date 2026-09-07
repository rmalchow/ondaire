#include "mdns_adv.h"
#include "config.h"
#include "wire.h"

#include <stdio.h>
#include <string.h>
#include "board.h"
#include "esp_app_desc.h"
#include "esp_log.h"
#include "mdns.h"
#include "mgmt.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"

static const char *TAG = "mdns";

// ESP-IDF mDNS fully announces (PTR+SRV+TXT+A) on registration and on any service
// change, but the control-plane master browses with grandcat/zeroconf, which
// catches that announcement yet does NOT re-derive an ESP-IDF service from its
// periodic PTR browse queries. So if the master (re)starts after we've already
// booted, it never discovers us (avahi does — it caches the boot announce). Fix:
// re-announce on a timer. mdns_service_port_set() re-announces WITH the A record
// (include_ip=true) and without a goodbye, so a freshly started master picks us
// up within one interval and existing ones don't see us flap.
#define MDNS_REANNOUNCE_MS  30000

static uint16_t s_control_port;

static void reannounce_task(void *arg) {
    (void)arg;
    for (;;) {
        vTaskDelay(pdMS_TO_TICKS(MDNS_REANNOUNCE_MS));
        mdns_service_port_set("_ondaire", "_tcp", s_control_port);
    }
}

bool mdns_adv_start(void) {
    ens_config_t *cfg = config_get();
    if (mdns_init() != ESP_OK) { ESP_LOGE(TAG, "mdns_init failed"); return false; }

    char idhex[33];
    config_node_id_hex(idhex);

    // Hostname: ondaire-<first 4 hex of id> → unique on the LAN.
    char host[32];
    snprintf(host, sizeof host, "ondaire-%c%c%c%c", idhex[0], idhex[1], idhex[2], idhex[3]);
    mdns_hostname_set(host);

    // The mDNS INSTANCE NAME must be the node id (32 hex), exactly like the Go
    // nodes (discovery keys peers by a stable, unique instance). Using a friendly
    // name here breaks re-discovery: a master caches the instance under one id and
    // won't re-register it when the id changes. The friendly label rides the
    // `name` TXT key instead (parse.go → Peer.Name), matching the reference nodes.
    mdns_instance_name_set(idhex);

    char ctrl[8], rate[8], mgmt[8];
    snprintf(ctrl, sizeof ctrl, "%u", (unsigned)cfg->control_port);
    snprintf(rate, sizeof rate, "%u", (unsigned)WIRE_SAMPLE_RATE);
    // The management API's port, or "0" when it is not running — which is the state
    // of every node with no credential configured. Advertising 0 rather than
    // omitting the key keeps the answer explicit: the node is saying "no management
    // surface here", not staying silent about one.
    snprintf(mgmt, sizeof mgmt, "%u", (unsigned)mgmt_port());

    // Advertise both codecs: the jitter buffer holds full PCM frames in PSRAM and
    // the TCP path carries them, so a PCM group works (opus stays preferred over
    // Wi-Fi/UDP since raw PCM fragments past the MTU). queue=0 in v1 (no clean APLL
    // actuation → accept drift, §9). hwvol=0 (software gain). input=0.
    // Firmware identity. `ver` is the RUNNING application's version, straight from
    // the image descriptor the bootloader loaded (esp_app_get_description()), never a
    // constant maintained by hand — so it cannot disagree with what is actually
    // executing, and it changes by itself when the app changes. The Go side has read
    // this key for every role since long before ESP32 nodes set it
    // (internal/discovery/parse.go → Peer.AppVersion); until now they simply left it
    // empty and showed up in the UI with no version at all.
    //
    // `board` is the build-system board id (BOARD_PROFILE), which is what names a
    // firmware image — deliberately NOT BOARD_NAME, which is a human label two boards
    // can share.
    const esp_app_desc_t *app = esp_app_get_description();

    mdns_txt_item_t txt[] = {
        { "id",      idhex },
        { "role",    "playback" },
        { "control", ctrl },
        { "name",    cfg->name },
        { "ver",     app->version },
        { "board",   BOARD_PROFILE },
        { "mgmt",    mgmt },
        // `ota=1` is a PROMISE that this firmware honours an update order, not a
        // description of its version. The master requires it before offering an
        // update, because a version number cannot answer the question: `ver` and
        // `board` shipped before the update path existed, so firmware exists that
        // names a version and would silently drop the order — leaving a speaker
        // apparently updating forever. Advertised here only because ota.c is built
        // into this image.
        { "ota",     "1" },
        { "codecs",  "opus,pcm" },
        { "rate",    rate },
        { "hwvol",   "0" },
        { "delayms", "0" },
        { "queue",   cfg->has_apll ? "0" : "0" },   // v1: 0 until the servo actuates
        { "input",   "0" },
    };
    esp_err_t err = mdns_service_add(idhex, "_ondaire", "_tcp",
                                     cfg->control_port, txt, sizeof txt / sizeof txt[0]);
    if (err != ESP_OK) { ESP_LOGE(TAG, "service_add failed: %s", esp_err_to_name(err)); return false; }
    ESP_LOGI(TAG, "advertising _ondaire._tcp host=%s.local control=%u id=%s name=%s ver=%s board=%s",
             host, (unsigned)cfg->control_port, idhex, cfg->name, app->version, BOARD_PROFILE);

    // Periodic re-announce so a master that (re)starts after us still finds us.
    s_control_port = cfg->control_port;
    xTaskCreate(reannounce_task, "mdns_reann", 2560, NULL, 4, NULL);
    return true;
}
