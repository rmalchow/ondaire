#!/usr/bin/env bash
# Host-side unit tests for the firmware's pure logic (config_validate + auth.c).
# Needs only gcc and libmbedcrypto — no ESP-IDF, no device, no toolchain.
#
#   ./run.sh
#
# Wants mbedtls 3.x — the version ESP-IDF v5.4 builds against, and the one with
# mbedtls_pkcs5_pbkdf2_hmac_ext. mbedtls 2.28 predates that call and mbedtls 4 dropped
# pkcs5.h entirely, so neither works:
#   Fedora 40+      dnf install mbedtls-devel        (3.6)
#   Debian trixie+  apt install libmbedtls-dev       (3.6) — what CI uses
#   Alpine          ships mbedtls 4; not usable here
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MAIN="$HERE/../../main"
OUT="${TMPDIR:-/tmp}/ondaire-fw-hosttest"

# -DHOST_TEST is not needed: the stub headers shadow the ESP-IDF ones purely by
# include order, so the firmware sources compile unmodified. If a source ever needs
# an #ifdef to build here, that is a signal the logic wants extracting, not a flag.
${CC:-cc} -std=c11 -Wall -Wextra -Werror -g -O1 \
  -I"$HERE/stubs" -I"$MAIN" -I"$HERE/../../boards" \
  "$HERE/test_main.c" "$HERE/stubs.c" "$MAIN/auth.c" "$MAIN/config.c" \
  -lmbedcrypto -o "$OUT"

"$OUT"
