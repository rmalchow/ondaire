// Host-side unit tests for the firmware's pure logic: the configuration validator
// and the management-credential hashing in auth.c.
//
// These run on the build machine (gcc + libmbedcrypto), NOT on a device — see
// esp32/test/host/README.md for why that is the right trade and what it cannot
// cover. Run them with esp32/test/host/run.sh.
#include <stdio.h>
#include <string.h>

#include "auth.h"
#include "config.h"

static int failures = 0;

#define CHECK(cond, ...)                                                       \
    do {                                                                       \
        if (!(cond)) {                                                         \
            printf("  FAIL %s:%d: ", __func__, __LINE__);                      \
            printf(__VA_ARGS__);                                               \
            printf("\n");                                                      \
            failures++;                                                        \
        }                                                                      \
    } while (0)

// A configuration that passes every rule, so each test can break exactly one thing
// and know that is what the validator objected to.
static ens_config_t valid_config(void) {
    ens_config_t c;
    memset(&c, 0, sizeof c);
    c.i2s_bclk = 5; c.i2s_lrck = 6; c.i2s_dout = 7; c.i2s_mclk = -1;
    c.enc_a = 1; c.enc_b = 2; c.enc_sw = 3;
    c.led = -1; c.amp_en = -1; c.dac_en = -1; c.i2c_sda = -1; c.i2c_scl = -1;
    c.dac = 0; c.codec_pref = 0;
    c.buffer_ms = 150;
    c.control_port = 9300;
    c.mgmt_port = 9301;
    c.vol = 60;
    c.min_rssi = 0;
    c.disc_mode = 0;
    const char *why = NULL;
    auth_set_plain(&c, "a-long-enough-credential", &why);
    return c;
}

// --- config_validate: the credential rule (design D4) -----------------------

// A credential is optional. An existing speaker reads back cred_iters == 0, and
// renaming it must not fail for want of a password that guards nothing a rename can
// reach — only firmware updates are gated (design D4).
static void test_validate_accepts_no_credential(void) {
    ens_config_t c = valid_config();
    c.cred_iters = 0;                       // as an already-deployed node reads back
    memset(c.cred_salt, 0, sizeof c.cred_salt);
    memset(c.cred_hash, 0, sizeof c.cred_hash);
    const char *reason = NULL;
    CHECK(config_validate(&c, &reason), "a node with no credential must still save config: %s",
          reason ? reason : "(no reason)");
}

// Optional, but not weak: a credential that IS set must meet the node's floor, or
// the hash it stores is cheap to reverse and nothing about the node looks wrong.
static void test_validate_rejects_weak_work_factor(void) {
    ens_config_t c = valid_config();
    c.cred_iters = 1;                       // a client trying to store a cheap hash
    const char *reason = NULL;
    CHECK(!config_validate(&c, &reason), "config below the iteration floor must not validate");
    CHECK(reason && strstr(reason, "work factor"), "reason should name the work factor, got %s",
          reason ? reason : "(null)");
}

static void test_validate_accepts_a_configured_credential(void) {
    ens_config_t c = valid_config();
    const char *reason = NULL;
    CHECK(config_validate(&c, &reason), "a fully configured node must validate: %s",
          reason ? reason : "(no reason)");
}

// The management port must not collide with the control port — the server takes
// port+1 for its own control socket, so an adjacent pair is a collision too.
static void test_validate_rejects_colliding_mgmt_port(void) {
    ens_config_t c = valid_config();
    const char *reason = NULL;
    c.mgmt_port = c.control_port;
    CHECK(!config_validate(&c, &reason), "identical ports must be rejected");
    c.mgmt_port = (uint16_t)(c.control_port - 1);   // its ctrl socket would be control_port
    CHECK(!config_validate(&c, &reason), "adjacent ports must be rejected");
    CHECK(reason && strstr(reason, "collides"), "reason should say collides, got %s",
          reason ? reason : "(null)");
    c.mgmt_port = 0;
    CHECK(!config_validate(&c, &reason), "port 0 must be rejected");
}

// The credential rule must not have displaced the rules that were already there.
static void test_validate_still_catches_pin_collisions(void) {
    ens_config_t c = valid_config();
    c.enc_a = c.i2s_bclk;
    const char *reason = NULL;
    CHECK(!config_validate(&c, &reason), "duplicate gpio must still be rejected");
    CHECK(reason && strstr(reason, "gpio"), "reason should name the gpio, got %s",
          reason ? reason : "(null)");
}

// --- auth.c -----------------------------------------------------------------

static void test_too_short_credential_is_rejected(void) {
    ens_config_t c;
    memset(&c, 0, sizeof c);
    const char *reason = NULL;
    CHECK(!auth_set_plain(&c, "short", &reason), "an 5-character credential must be refused");
    CHECK(reason && strstr(reason, "12 characters"), "reason should name the length rule, got %s",
          reason ? reason : "(null)");
    CHECK(!auth_configured(&c), "a refused credential must leave the node unconfigured");
}

static void test_minimum_length_is_the_boundary(void) {
    ens_config_t c;
    memset(&c, 0, sizeof c);
    const char *reason = NULL;
    CHECK(!auth_set_plain(&c, "12345678901", &reason), "11 characters is below the minimum");
    CHECK(auth_set_plain(&c, "123456789012", &reason), "12 characters is the minimum and must pass");
}

static void test_verify_accepts_the_right_credential(void) {
    ens_config_t c = valid_config();
    CHECK(auth_verify(&c, "a-long-enough-credential", strlen("a-long-enough-credential")),
          "the credential that was set must verify");
}

static void test_verify_rejects_a_wrong_credential(void) {
    ens_config_t c = valid_config();
    CHECK(!auth_verify(&c, "a-long-enough-credentiaL", strlen("a-long-enough-credentiaL")),
          "a one-character difference must not verify");
    CHECK(!auth_verify(&c, "", 0), "an empty credential must not verify");
    CHECK(!auth_verify(&c, "a-long-enough-credential-plus", strlen("a-long-enough-credential-plus")),
          "a longer credential sharing a prefix must not verify");
}

static void test_unconfigured_node_authenticates_nobody(void) {
    ens_config_t c;
    memset(&c, 0, sizeof c);
    CHECK(!auth_configured(&c), "a zeroed config has no credential");
    CHECK(!auth_verify(&c, "anything at all", strlen("anything at all")),
          "a node with no credential must reject every presented value, not accept any");
}

// The property that makes a stolen flash dump useless across a fleet: the same
// credential on two nodes stores two different hashes.
static void test_same_credential_different_salt_differs(void) {
    ens_config_t a, b;
    memset(&a, 0, sizeof a);
    memset(&b, 0, sizeof b);
    const char *reason = NULL;
    CHECK(auth_set_plain(&a, "identical-credential", &reason), "set on a");
    CHECK(auth_set_plain(&b, "identical-credential", &reason), "set on b");
    CHECK(memcmp(a.cred_salt, b.cred_salt, sizeof a.cred_salt) != 0, "salts must differ");
    CHECK(memcmp(a.cred_hash, b.cred_hash, sizeof a.cred_hash) != 0,
          "same credential under different salts must hash differently");
    // …and each still verifies its own.
    CHECK(auth_verify(&a, "identical-credential", strlen("identical-credential")), "a verifies");
    CHECK(auth_verify(&b, "identical-credential", strlen("identical-credential")), "b verifies");
}

// --- auth_set_hashed: the network rotation path (design D2) -----------------

static void test_hashed_rotation_enforces_the_iteration_floor(void) {
    ens_config_t c = valid_config();
    uint8_t salt[16] = { 1 }, hash[32] = { 2 };
    const char *reason = NULL;
    CHECK(!auth_set_hashed(&c, salt, sizeof salt, hash, sizeof hash, 1, &reason),
          "a work factor of 1 must be refused however the client asks");
    CHECK(reason && strstr(reason, "minimum"), "reason should name the minimum, got %s",
          reason ? reason : "(null)");
    CHECK(auth_verify(&c, "a-long-enough-credential", strlen("a-long-enough-credential")),
          "a refused rotation must leave the previous credential working");
}

static void test_hashed_rotation_checks_field_sizes(void) {
    ens_config_t c = valid_config();
    uint8_t salt[16] = { 1 }, hash[32] = { 2 };
    const char *reason = NULL;
    CHECK(!auth_set_hashed(&c, salt, 8, hash, sizeof hash, ONDAIRE_KDF_ITERS, &reason),
          "a short salt must be refused");
    CHECK(!auth_set_hashed(&c, salt, sizeof salt, hash, 16, ONDAIRE_KDF_ITERS, &reason),
          "a short hash must be refused");
}

static void test_hashed_rotation_takes_effect(void) {
    // What a client does: pick a salt, run the same KDF, send salt+hash+iterations.
    ens_config_t client;
    memset(&client, 0, sizeof client);
    const char *reason = NULL;
    CHECK(auth_set_plain(&client, "the-new-credential", &reason), "client-side hash");

    ens_config_t node = valid_config();
    CHECK(auth_set_hashed(&node, client.cred_salt, sizeof client.cred_salt,
                          client.cred_hash, sizeof client.cred_hash,
                          client.cred_iters, &reason),
          "a well-formed rotation must be accepted: %s", reason ? reason : "");
    CHECK(auth_verify(&node, "the-new-credential", strlen("the-new-credential")),
          "the new credential must authenticate after rotation");
    CHECK(!auth_verify(&node, "a-long-enough-credential", strlen("a-long-enough-credential")),
          "the old credential must stop working after rotation");
}

// --- hex decoding, which the rotation route parses untrusted input with -----

static void test_hex_decode(void) {
    uint8_t out[4];
    CHECK(auth_hex_decode("00ff10ab", 8, out, sizeof out), "well-formed hex decodes");
    CHECK(out[0] == 0x00 && out[1] == 0xff && out[2] == 0x10 && out[3] == 0xab, "decoded bytes");
    CHECK(auth_hex_decode("00FF10AB", 8, out, sizeof out), "uppercase decodes");
    CHECK(!auth_hex_decode("abc", 3, out, sizeof out), "odd length is refused");
    CHECK(!auth_hex_decode("zz", 2, out, sizeof out), "non-hex is refused");
    CHECK(!auth_hex_decode("0011223344", 10, out, sizeof out), "overlong input is refused");
}

int main(void) {
    struct { const char *name; void (*fn)(void); } tests[] = {
        { "validate accepts no credential", test_validate_accepts_no_credential },
        { "validate rejects a weak work factor", test_validate_rejects_weak_work_factor },
        { "validate accepts a configured credential", test_validate_accepts_a_configured_credential },
        { "validate rejects a colliding mgmt port", test_validate_rejects_colliding_mgmt_port },
        { "validate still catches pin collisions", test_validate_still_catches_pin_collisions },
        { "too-short credential is rejected", test_too_short_credential_is_rejected },
        { "minimum length is the boundary", test_minimum_length_is_the_boundary },
        { "verify accepts the right credential", test_verify_accepts_the_right_credential },
        { "verify rejects a wrong credential", test_verify_rejects_a_wrong_credential },
        { "unconfigured node authenticates nobody", test_unconfigured_node_authenticates_nobody },
        { "same credential, different salt, different hash", test_same_credential_different_salt_differs },
        { "rotation enforces the iteration floor", test_hashed_rotation_enforces_the_iteration_floor },
        { "rotation checks field sizes", test_hashed_rotation_checks_field_sizes },
        { "rotation takes effect", test_hashed_rotation_takes_effect },
        { "hex decoding", test_hex_decode },
    };
    size_t n = sizeof tests / sizeof tests[0];
    for (size_t i = 0; i < n; i++) {
        printf("%-52s", tests[i].name);
        int before = failures;
        tests[i].fn();
        printf("%s\n", failures == before ? " ok" : "");
    }
    printf("\n%zu tests, %d failure(s)\n", n, failures);
    return failures == 0 ? 0 : 1;
}
