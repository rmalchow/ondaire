// app_main.c — ondaire playback node entry point. Brings up config + local control
// (encoder, USB console) so a board is always configurable over USB. If Wi-Fi is
// provisioned it connects (bounded wait); on success it starts the audio pipeline +
// the data plane (net_audio) + the v2 control plane (control) + the mDNS advert, then
// idles until a master ATTACHes it (or self-attaches in fixed-master mode). If the
// board is unprovisioned, OR its stored creds fail to get an IP, it falls into the
// Wi-Fi captive portal (provision.c) instead — Tasmota-style first-run setup.
#include <stdio.h>
#include <string.h>
#include "esp_log.h"
#include "esp_system.h"
#include "nvs_flash.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"

#include "config.h"
#include "clock.h"
#include "player.h"
#include "encoder.h"
#include "console.h"
#include "netif.h"
#include "net_audio.h"
#include "control.h"
#include "mdns_adv.h"
#include "mgmt.h"
#include "ota.h"
#include "auth.h"
#include "provision.h"
#include "wire.h"

static const char *TAG = "main";

// Parse "a.b.c.d" → host-order uint32. Returns 0 on failure.
static uint32_t parse_ipv4(const char *s) {
    unsigned a, b, c, d;
    if (sscanf(s, "%u.%u.%u.%u", &a, &b, &c, &d) != 4) return 0;
    if (a > 255 || b > 255 || c > 255 || d > 255) return 0;
    return (a << 24) | (b << 16) | (c << 8) | d;
}

// Brought up once the netif has an IP: data plane + control plane + mDNS.
static void services_task(void *arg) {
    (void)arg;
    netif_wait_ip(-1);   // block until connected
    net_audio_init();
    ens_config_t *cfg = config_get();
    control_init(cfg->control_port);
    // Management API, before the advert so the port is known when we announce it.
    // Starts only if a credential is configured; a node without one stays a perfectly
    // good speaker with no remote administration (design D3). Note this runs ONLY on
    // the has-an-IP path, and the captive portal runs only on the other one, so the
    // two httpd instances can never coexist — RAM is budgeted for one.
    mgmt_start(cfg->mgmt_port);
    mdns_adv_start();

    // The rollback gate. A freshly installed image is on probation until this runs,
    // and any reset before it boots the PREVIOUS firmware instead. It is called here
    // — after an IP and after the advert registered — and deliberately not at
    // app_main entry, because the failure worth surviving is exactly a change that
    // boots fine and cannot get back on the network. Cancelling the rollback before
    // proving that would make such a change permanent and the speaker unreachable.
    ota_mark_healthy();

    if (cfg->disc_mode == 1) {
        // Fixed-master bench fallback (PLAYER §11): self-attach, no master driving.
        uint32_t mip = parse_ipv4(cfg->master_ip);
        if (mip) {
            ESP_LOGI(TAG, "fixed-master mode: attaching %s", cfg->master_ip);
            net_audio_attach(mip, cfg->source_port, mip, cfg->stream_port,
                             cfg->codec_pref == 1 ? WIRE_CODEC_PCM : WIRE_CODEC_OPUS,
                             WIRE_TRANSPORT_UDP, cfg->buffer_ms);
        } else {
            ESP_LOGW(TAG, "disc_mode=1 but master_ip invalid");
        }
    } else {
        ESP_LOGI(TAG, "idle — waiting for a master to ATTACH (mDNS-discovered)");
    }
    vTaskDelete(NULL);
}

void app_main(void) {
    esp_err_t err = nvs_flash_init();
    if (err == ESP_ERR_NVS_NO_FREE_PAGES || err == ESP_ERR_NVS_NEW_VERSION_FOUND) {
        nvs_flash_erase();
        nvs_flash_init();
    }

    ens_config_t *cfg = config_load();
    char idhex[33]; config_node_id_hex(idhex);
    ESP_LOGI(TAG, "ondaire playback node — id=%s name=%s", idhex, cfg->name);

    clock_init();

    // Bring Wi-Fi up FIRST so its driver gets first dibs on contiguous internal
    // RAM for the large RX/TX buffers it allocates at init (the jitter buffer now
    // lives in PSRAM, so this is just good hygiene — it was load-bearing on the
    // 320 KB no-PSRAM parts, where player_init first OOMed Wi-Fi: "malloc buffer
    // fail / Expected to init N rx buffer").
    // A Wi-Fi change that arrived over the network is STAGED, not applied (design
    // D6): we boot into it, and keep it only if it actually gets us onto the
    // network. Try it FIRST — the live pair is the fallback, and it is known to have
    // worked, so the order matters: trying the known-good one first would never
    // exercise the new pair at all.
    bool trying_pending = config_wifi_pending();
    const char *ssid = trying_pending ? cfg->wifi_ssid_pending : cfg->wifi_ssid;
    const char *pass = trying_pending ? cfg->wifi_pass_pending : cfg->wifi_pass;
    if (trying_pending)
        ESP_LOGW(TAG, "trying staged wifi credentials for \"%s\" (falling back to "
                      "\"%s\" if they do not connect)", ssid, cfg->wifi_ssid);

    bool have_wifi = ssid[0] != '\0';
    if (have_wifi) netif_wifi_start(ssid, pass);

    if (!player_init(cfg)) { ESP_LOGE(TAG, "player init failed"); }
    encoder_init(cfg->enc_a, cfg->enc_b, cfg->enc_sw);
    console_init();   // always available for USB (re)provisioning + test tone

    // Provisioned and connected → normal audio path. Bounded wait so a board whose
    // stored AP is gone doesn't block here forever; on timeout we fall into the portal.
    bool up = have_wifi && netif_wait_ip(CONFIG_ONDAIRE_STA_CONNECT_TIMEOUT_MS);

    if (trying_pending) {
        // What counts as proof that the new credentials work: an IP address.
        //
        // The alternative considered was "the master has seen us", which is a
        // stronger statement about the node being useful — and the wrong test,
        // because it couples every Wi-Fi change to a master being switched on. A
        // household whose master is off for the evening would have every speaker
        // quietly revert. Getting an IP is self-contained, needs nothing else on the
        // network to be running, and is exactly the thing a wrong SSID or a wrong
        // passphrase fails to produce.
        //
        // It is not a perfect test: a node could associate to some other network of
        // the same name and get an address there. That is the same failure the
        // operator would have caused by typing that SSID at the speaker itself, and
        // no reachability test we can run from here distinguishes it.
        if (up) {
            config_wifi_commit();
        } else {
            ESP_LOGW(TAG, "staged wifi credentials did not connect — reverting to \"%s\"",
                     cfg->wifi_ssid);
            config_wifi_discard();
            if (cfg->wifi_ssid[0] != '\0' &&
                netif_wifi_switch(cfg->wifi_ssid, cfg->wifi_pass)) {
                up = netif_wait_ip(CONFIG_ONDAIRE_STA_CONNECT_TIMEOUT_MS);
            }
        }
    }

    // A freshly installed image that cannot get onto the network must REBOOT, not
    // fall into the portal. The bootloader reverts to the previous firmware on the
    // next reset of an unverified image — so a node that settles into the portal
    // instead would never reset, never revert, and the bad image would be permanent.
    // That is precisely the failure the rollback exists to catch, and without this
    // the whole mechanism is inert.
    if (!up && ota_on_probation()) {
        ESP_LOGE(TAG, "new firmware could not reach the network — rebooting to roll "
                      "back to the previous version");
        vTaskDelay(pdMS_TO_TICKS(200));
        esp_restart();
    }

    // No management password → the setup portal, even though the network is right
    // here and working. The case this exists for is an upgrade from firmware that
    // predates over-the-air updates: such a node has Wi-Fi credentials and no
    // password, so it would otherwise rejoin silently and be the one thing this
    // whole feature exists to prevent — a speaker that cannot be updated without a
    // cable. Landing in the portal makes the missing password impossible to ignore
    // and fixable from a phone.
    //
    // The cost is real and worth stating: a node in this state does not play until
    // someone sets the password. That is the intended trade — a silent speaker you
    // can fix from the sofa beats a working one that needs a ladder later.
    if (up && !auth_configured(cfg)) {
        ESP_LOGW(TAG, "no management password set — opening the setup portal so one "
                      "can be set without a cable (the speaker stays off the air "
                      "until it is)");
        netif_wifi_suppress_reconnect();
        provision_start(true);
        return;
    }

    if (up) {
        xTaskCreate(services_task, "services", 3072, NULL, 5, NULL);
        return;
    }

    // Unprovisioned, or stored creds failed to get an IP → Tasmota-style captive
    // portal (open AP + web setup). It self-destructs after the portal window and
    // the node goes inert; the USB console stays live as the wired fallback.
    if (have_wifi) {
        ESP_LOGW(TAG, "no IP after %d ms — opening Wi-Fi captive portal",
                 CONFIG_ONDAIRE_STA_CONNECT_TIMEOUT_MS);
        // Reaching here having tried the staged pair means the fallback failed too:
        // the stored network is genuinely gone, not merely mis-typed. The staged
        // pair has already been discarded, so the portal starts from the live one.
        provision_start(true);    // STA already inited; add the AP alongside it
    } else {
        ESP_LOGW(TAG, "no Wi-Fi configured — opening captive portal "
                      "(or provision over USB, then reboot)");
        provision_start(false);   // bring Wi-Fi up from scratch in AP+STA
    }
}
