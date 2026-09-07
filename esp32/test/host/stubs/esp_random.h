// Host-test stub: a deterministic "random" fill. Deterministic is FINE here and
// better than real entropy — a test that asserts two salts differ must be able to
// rely on the generator advancing, not on luck.
#pragma once
#include <stddef.h>
#include <stdint.h>
void esp_fill_random(void *buf, size_t len);
