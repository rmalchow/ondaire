#include "console.h"
#include "cfgapi.h"
#include "config.h"
#include "wire.h"
#include "i2s_out.h"
#include "player.h"

#include <fcntl.h>
#include <math.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>
#include "cJSON.h"
#include "esp_log.h"
#include "esp_system.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "sdkconfig.h"
#if CONFIG_ESP_CONSOLE_USB_SERIAL_JTAG
#include "driver/usb_serial_jtag.h"
#include "driver/usb_serial_jtag_vfs.h"
#endif

static const char *TAG = "console";
#define CMD_LINE_MAX 512

static void reply_ok(void)            { printf("{\"ok\":true}\n"); fflush(stdout); }
static void reply_err(const char *m)  { printf("{\"ok\":false,\"err\":\"%s\"}\n", m); fflush(stdout); }

static void do_get(void) {
    cJSON *root = cJSON_CreateObject();
    cJSON_AddTrueToObject(root, "ok");
    cJSON_AddItemToObject(root, "cfg", cfgapi_snapshot());   // shared with mgmt.c
    char *s = cJSON_PrintUnformatted(root);
    printf("%s\n", s); fflush(stdout);
    cJSON_free(s);
    cJSON_Delete(root);
}

static void do_set(cJSON *cmd) {
    // CFGAPI_ORIGIN_LOCAL: this transport is USB, so a plaintext `cred` is accepted
    // and hashed on the node. Nothing else about the verb differs from HTTP — the
    // field list, validation and persistence are all shared (design D5).
    const char *reason = NULL;
    if (!cfgapi_apply(cJSON_GetObjectItem(cmd, "cfg"), CFGAPI_ORIGIN_LOCAL, NULL, &reason)) {
        reply_err(reason ? reason : "invalid");
        return;
    }
    reply_ok();
}

// 1 kHz test tone on the configured I2S — confirms DAC wiring before joining a group.
static void do_tone(void) {
    if (player_attached()) { reply_err("busy (attached to a group)"); return; }
    static int16_t frame[WIRE_FRAME_SAMPLES * WIRE_CHANNELS];
    const float step = 2.0f * (float)M_PI * 1000.0f / (float)WIRE_SAMPLE_RATE;
    float ph = 0;
    for (int f = 0; f < 50; f++) {   // ~1 s
        for (int i = 0; i < WIRE_FRAME_SAMPLES; i++) {
            int16_t s = (int16_t)(8000.0f * sinf(ph));
            ph += step; if (ph > 2 * (float)M_PI) ph -= 2 * (float)M_PI;
            frame[i * 2] = s; frame[i * 2 + 1] = s;
        }
        i2s_out_write(frame, sizeof frame);
    }
    reply_ok();
}

static void handle_line(char *line) {
    cJSON *cmd = cJSON_Parse(line);
    if (!cmd) return;   // not JSON (log noise / Improv frames) → ignore
    cJSON *c = cJSON_GetObjectItem(cmd, "cmd");
    if (cJSON_IsString(c)) {
        if (!strcmp(c->valuestring, "get")) do_get();
        else if (!strcmp(c->valuestring, "set")) do_set(cmd);
        else if (!strcmp(c->valuestring, "test")) do_tone();
        else if (!strcmp(c->valuestring, "reboot")) { reply_ok(); vTaskDelay(pdMS_TO_TICKS(100)); esp_restart(); }
        else reply_err("unknown cmd");
    }
    cJSON_Delete(cmd);
}

static void console_task(void *arg) {
    (void)arg;
    fcntl(STDIN_FILENO, F_SETFL, fcntl(STDIN_FILENO, F_GETFL) | O_NONBLOCK);
    char line[CMD_LINE_MAX];
    int len = 0;
    for (;;) {
        char ch;
        int r = read(STDIN_FILENO, &ch, 1);
        if (r != 1) { vTaskDelay(pdMS_TO_TICKS(20)); continue; }
        if (ch == '\r') continue;
        if (ch == '\n') {
            line[len] = '\0';
            if (len) handle_line(line);
            len = 0;
        } else if (len < CMD_LINE_MAX - 1) {
            line[len++] = ch;
        } else {
            len = 0;   // overrun → drop the line
        }
    }
}

bool console_init(void) {
#if CONFIG_ESP_CONSOLE_USB_SERIAL_JTAG
    // Native USB-Serial-JTAG console (Super Mini / S3-Zero / DevKitC): install the
    // driver and route the VFS through it, or read(STDIN) never receives bytes —
    // the device never drains the USB OUT endpoint and host writes time out, so
    // provisioning is impossible. UART0 consoles (e.g. the S2 CH341 board) already
    // have a working stdin, hence the guard.
    usb_serial_jtag_driver_config_t ucfg = USB_SERIAL_JTAG_DRIVER_CONFIG_DEFAULT();
    usb_serial_jtag_driver_install(&ucfg);
    usb_serial_jtag_vfs_use_driver();
#endif
    xTaskCreate(console_task, "console", 4096, NULL, 7, NULL);
    ESP_LOGI(TAG, "USB JSON console ready ({\"cmd\":\"get\"})");
    return true;
}
