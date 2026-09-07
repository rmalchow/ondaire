#include "ota.h"

#include <string.h>

#include "board.h"
#include "esp_app_desc.h"
#include "esp_http_client.h"
#include "esp_log.h"
#include "esp_ota_ops.h"
#include "esp_system.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "mbedtls/sha256.h"
#include "player.h"

static const char *TAG = "ota";

// Chunk size and the yield between chunks. An unpaced bulk transfer fills the link
// and bufferbloats it, which on this device means the audio stream's own packets
// queue behind firmware bytes and arrive late — the same failure the TCP prime burst
// is paced to avoid. 4 KB with a tick between them is roughly 2 Mbit/s: a 1 MB image
// in about four seconds, and nowhere near enough to crowd a 1.5 Mbit/s audio stream.
#define OTA_CHUNK       4096
#define OTA_PACE_MS     10

// How long a finished update waits for silence before giving up and rebooting
// anyway. Long enough not to interrupt an album; short enough that "I pressed update
// an hour ago" is never the story.
#define OTA_REBOOT_WAIT_MS (30 * 60 * 1000)

static struct {
    volatile ota_phase_t phase;
    volatile uint8_t     progress;
    volatile ota_fail_t  fail;
    ota_order_t          order;      // the order being worked on
    bool                 have_order;
    TaskHandle_t         task;
    volatile bool        pending;    // installed, waiting for silence to reboot
    volatile bool        probation;  // running an image that has not proved itself
} s;

// --- helpers ----------------------------------------------------------------

static bool digest_of_running(uint8_t out[32]) {
    const esp_partition_t *run = esp_ota_get_running_partition();
    if (!run) return false;
    // esp_partition_get_sha256 gives the image's own digest, which is what the
    // catalog publishes, so "am I already running this?" is a direct comparison
    // rather than a version-string guess.
    return esp_partition_get_sha256(run, out) == ESP_OK;
}

static void fail(ota_fail_t why) {
    s.fail = why;
    s.phase = OTA_PHASE_FAILED;
    ESP_LOGE(TAG, "update failed (reason=%d) — still running the previous firmware",
             (int)why);
}

// --- the transfer ------------------------------------------------------------

static void ota_task(void *arg) {
    (void)arg;
    const ota_order_t *o = &s.order;
    esp_http_client_config_t hcfg = {
        .url = o->url,
        .timeout_ms = 15000,
        .keep_alive_enable = false,
    };
    esp_http_client_handle_t cli = esp_http_client_init(&hcfg);
    if (!cli) { fail(OTA_FAIL_HTTP); s.task = NULL; vTaskDelete(NULL); return; }

    const esp_partition_t *slot = esp_ota_get_next_update_partition(NULL);
    esp_ota_handle_t h = 0;
    mbedtls_sha256_context sha;
    mbedtls_sha256_init(&sha);
    uint8_t *buf = NULL;
    bool ok = false;

    if (!slot) { fail(OTA_FAIL_FLASH); goto done; }
    if (o->size > slot->size) { fail(OTA_FAIL_NO_SPACE); goto done; }

    if (esp_http_client_open(cli, 0) != ESP_OK) { fail(OTA_FAIL_HTTP); goto done; }
    if (esp_http_client_fetch_headers(cli) < 0) { fail(OTA_FAIL_HTTP); goto done; }
    if (esp_http_client_get_status_code(cli) != 200) {
        ESP_LOGE(TAG, "fetch returned HTTP %d", esp_http_client_get_status_code(cli));
        fail(OTA_FAIL_HTTP);
        goto done;
    }

    // esp_ota_begin ERASES the target slot, so it happens only after the transfer
    // has actually started returning bytes — an unreachable URL should not cost the
    // fallback image.
    if (esp_ota_begin(slot, o->size, &h) != ESP_OK) { h = 0; fail(OTA_FAIL_FLASH); goto done; }
    mbedtls_sha256_starts(&sha, 0);
    buf = malloc(OTA_CHUNK);
    if (!buf) { fail(OTA_FAIL_FLASH); goto done; }

    uint32_t got = 0;
    while (got < o->size) {
        int n = esp_http_client_read(cli, (char *)buf, OTA_CHUNK);
        if (n < 0) { fail(OTA_FAIL_HTTP); goto done; }
        if (n == 0) {
            // Connection closed early: the stated length is part of the order, so a
            // short read is a truncated image, not a smaller one.
            ESP_LOGE(TAG, "transfer ended at %lu of %lu bytes",
                     (unsigned long)got, (unsigned long)o->size);
            fail(OTA_FAIL_HTTP);
            goto done;
        }
        if ((uint32_t)n > o->size - got) { fail(OTA_FAIL_HTTP); goto done; }  // longer than stated
        if (esp_ota_write(h, buf, n) != ESP_OK) { fail(OTA_FAIL_FLASH); goto done; }
        mbedtls_sha256_update(&sha, buf, n);
        got += (uint32_t)n;
        s.progress = (uint8_t)((uint64_t)got * 100 / o->size);
        vTaskDelay(pdMS_TO_TICKS(OTA_PACE_MS));   // pacing, see OTA_CHUNK
    }

    s.phase = OTA_PHASE_VERIFYING;
    uint8_t sum[32];
    mbedtls_sha256_finish(&sha, sum);
    if (memcmp(sum, o->sha256, sizeof sum) != 0) {
        // The bytes arrived intact as far as TCP is concerned and are still wrong:
        // a truncated file on the master, the wrong image for this board, or a
        // corrupted one. The boot partition has not moved and will not.
        fail(OTA_FAIL_BAD_DIGEST);
        goto done;
    }

    // esp_ota_end runs ESP-IDF's own validation, including the chip-target check in
    // the image's descriptor — a second, independent guard against an image for the
    // wrong silicon, after the board-profile check that ran before any transfer.
    if (esp_ota_end(h) != ESP_OK) { h = 0; fail(OTA_FAIL_FLASH); goto done; }
    h = 0;
    if (esp_ota_set_boot_partition(slot) != ESP_OK) { fail(OTA_FAIL_FLASH); goto done; }

    ok = true;
    s.progress = 100;
    s.pending = true;
    s.phase = OTA_PHASE_PENDING_REBOOT;
    ESP_LOGI(TAG, "image installed and verified; rebooting when idle");

done:
    if (h) esp_ota_abort(h);
    mbedtls_sha256_free(&sha);
    free(buf);
    esp_http_client_close(cli);
    esp_http_client_cleanup(cli);
    s.task = NULL;

    if (ok) {
        // Deferred reboot: never cut off music that is playing. The bounded wait
        // stops a speaker that is playing all evening from silently never applying
        // an update the operator believes landed.
        TickType_t deadline = xTaskGetTickCount() + pdMS_TO_TICKS(OTA_REBOOT_WAIT_MS);
        while (player_playing() && xTaskGetTickCount() < deadline)
            vTaskDelay(pdMS_TO_TICKS(500));
        ESP_LOGW(TAG, "rebooting into the new firmware");
        vTaskDelay(pdMS_TO_TICKS(200));
        esp_restart();
    }
    vTaskDelete(NULL);
}

// --- entry points ------------------------------------------------------------

ota_offer_t ota_begin(const ota_order_t *order, ota_fail_t *why) {
    *why = OTA_FAIL_NONE;

    // Board profile FIRST, before anything is opened or erased. An image for another
    // board drives the wrong DAC on the wrong pins — a brick recoverable only over
    // USB, which is the exact trip this feature exists to avoid.
    if (strcmp(order->board, BOARD_PROFILE) != 0) {
        ESP_LOGE(TAG, "order names board \"%s\"; this node is \"%s\"",
                 order->board, BOARD_PROFILE);
        *why = OTA_FAIL_WRONG_BOARD;
        s.fail = OTA_FAIL_WRONG_BOARD;
        s.phase = OTA_PHASE_FAILED;
        return OTA_REFUSED;
    }

    uint8_t running[32];
    if (digest_of_running(running) && memcmp(running, order->sha256, sizeof running) == 0)
        return OTA_ALREADY_RUNNING;

    if (s.task != NULL) {
        // Already working. The same image is the master re-asserting an order it is
        // not sure arrived; a different one is a genuine conflict.
        if (s.have_order && memcmp(s.order.sha256, order->sha256, sizeof s.order.sha256) == 0)
            return OTA_IN_PROGRESS;
        *why = OTA_FAIL_BUSY;
        return OTA_REFUSED;
    }
    if (s.pending) return OTA_IN_PROGRESS;   // installed already; waiting for silence

    // Playing: refuse rather than compete with the audio path for the radio. The
    // operator can update this speaker in a moment, and a refusal that names the
    // reason is a much better answer than a stutter. Note this asks whether audio is
    // actually flowing, not whether the speaker belongs to a group — every speaker
    // in use belongs to a group permanently.
    if (player_playing()) {
        *why = OTA_FAIL_PLAYING;
        s.fail = OTA_FAIL_PLAYING;
        s.phase = OTA_PHASE_FAILED;
        return OTA_REFUSED;
    }

    s.order = *order;
    s.have_order = true;
    s.fail = OTA_FAIL_NONE;
    s.progress = 0;
    s.phase = OTA_PHASE_DOWNLOADING;
    // Priority 4: below ctrl_rx (19) and ctrl_st (9), so a firmware transfer can
    // never starve the control or audio paths.
    if (xTaskCreate(ota_task, "ota", 6144, NULL, 4, &s.task) != pdPASS) {
        s.task = NULL;
        *why = OTA_FAIL_FLASH;
        s.phase = OTA_PHASE_FAILED;
        return OTA_REFUSED;
    }
    ESP_LOGI(TAG, "update accepted: %lu bytes from %s",
             (unsigned long)order->size, order->url);
    return OTA_ACCEPTED;
}

ota_phase_t ota_phase(void) { return s.phase; }
uint8_t ota_progress(void) { return s.progress; }
ota_fail_t ota_last_failure(void) { return s.fail; }
bool ota_pending_reboot(void) { return s.pending; }

void ota_playback_stopped(void) {
    // The waiting loop polls player_attached(), so there is nothing to signal; this
    // exists so the player does not need to know whether an update is pending.
}

bool ota_on_probation(void) {
    const esp_partition_t *run = esp_ota_get_running_partition();
    esp_ota_img_states_t st;
    if (!run || esp_ota_get_state_partition(run, &st) != ESP_OK) return false;
    return st == ESP_OTA_IMG_PENDING_VERIFY;
}

void ota_mark_healthy(void) {
    const esp_partition_t *run = esp_ota_get_running_partition();
    esp_ota_img_states_t st;
    if (!run || esp_ota_get_state_partition(run, &st) != ESP_OK) return;
    if (st != ESP_OTA_IMG_PENDING_VERIFY) return;

    // We are running a freshly installed image on probation, and we have just proved
    // the thing that matters: this firmware can get onto the network and be found.
    // Cancelling the rollback here — rather than at boot — is what makes a bad
    // netif.c change recoverable without a cable, which is the exact class of change
    // that motivated this feature.
    if (esp_ota_mark_app_valid_cancel_rollback() == ESP_OK) {
        s.probation = false;
        ESP_LOGI(TAG, "new firmware confirmed healthy; rollback cancelled");
    } else {
        ESP_LOGW(TAG, "could not mark the running image valid");
    }
}
