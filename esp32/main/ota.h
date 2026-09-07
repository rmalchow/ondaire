// ota.h — over-the-air firmware update for a playback node.
//
// The whole feature exists to delete one thing: the USB trip. A house full of
// speakers screwed to shelves, tucked behind furniture or built into a lamp cannot
// be updated by unmounting each one, so a fix that cannot travel over the network is
// a fix that never ships.
//
// The shape is deliberately conservative, because the failure mode is a brick on a
// device whose recovery is a cable and a ladder:
//
//   * the image is written to the OTA slot we are NOT running from, so the running
//     firmware survives every failure up to and including the last moment;
//   * the board profile is checked before a single byte is transferred, and the
//     digest before the boot pointer moves;
//   * a node that is playing refuses outright, and one that starts playing mid-
//     download finishes the download but holds the reboot;
//   * the new image is on probation until it proves it can rejoin the network, and
//     the bootloader reverts to the old one if it cannot (see ota_mark_healthy).
//
// The transfer runs on its own low-priority task so it can never starve the audio
// path, and is paced for the same reason.
#pragma once
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

// Update phases, reported over STATUS so an operator can watch progress. The
// numbering is wire-visible: append, never renumber.
typedef enum {
    OTA_PHASE_IDLE = 0,
    OTA_PHASE_DOWNLOADING = 1,
    OTA_PHASE_VERIFYING = 2,
    OTA_PHASE_PENDING_REBOOT = 3,
    OTA_PHASE_FAILED = 4,
} ota_phase_t;

// Why an update did not happen. Also wire-visible; append, never renumber.
typedef enum {
    OTA_FAIL_NONE = 0,
    OTA_FAIL_WRONG_BOARD = 1,   // image built for a different board profile
    OTA_FAIL_BAD_DIGEST = 2,    // received bytes do not match the stated SHA-256
    OTA_FAIL_HTTP = 3,          // could not fetch, or the transfer broke
    OTA_FAIL_NO_SPACE = 4,      // image larger than the inactive slot
    OTA_FAIL_PLAYING = 5,       // refused: this speaker is playing
    OTA_FAIL_BUSY = 6,          // an update for a different image is already running
    OTA_FAIL_FLASH = 7,         // esp_ota_* refused the image or the write failed
} ota_fail_t;

// One update order, as it arrives from the master.
typedef struct {
    char     url[192];      // where to fetch the image (plain HTTP, on the LAN)
    uint8_t  sha256[32];    // digest of the image the node must end up with
    uint32_t size;          // its exact length in bytes
    char     board[32];     // the board profile it was built for
} ota_order_t;

// The result of OFFERING an order — not of the update, which runs afterwards.
typedef enum {
    OTA_ACCEPTED = 0,       // the transfer has started
    OTA_ALREADY_RUNNING,    // this exact image is what we are running; nothing to do
    OTA_IN_PROGRESS,        // already downloading this same image; not restarted
    OTA_REFUSED,            // see the ota_fail_t out-param
} ota_offer_t;

// Validate and (if it passes) start an update in the background. Answers
// immediately — the caller must not wait for the transfer.
ota_offer_t ota_begin(const ota_order_t *order, ota_fail_t *why);

// Current phase, and 0..100 progress while downloading.
ota_phase_t ota_phase(void);
uint8_t ota_progress(void);
ota_fail_t ota_last_failure(void);

// True when the running image is newly installed and has not yet proved itself.
// A node in this state that CANNOT reach the network must reboot rather than settle
// into the captive portal: the bootloader reverts to the previous firmware on the
// next reset, so without a reset the rollback never happens and a bad image is
// permanent — the exact outcome the rollback exists to prevent.
bool ota_on_probation(void);

// Called once the node is demonstrably back on the network (IP + mDNS registered).
// Until this runs, a freshly installed image is on probation and any reset boots the
// previous firmware instead. Harmless to call when no update is pending.
void ota_mark_healthy(void);

// True when an image is installed and the node is only waiting for silence to
// reboot into it. player.c calls ota_playback_stopped() when it goes idle.
bool ota_pending_reboot(void);
void ota_playback_stopped(void);
