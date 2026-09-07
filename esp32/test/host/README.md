# Host-side firmware tests

`./run.sh` compiles a few **real firmware sources** — not copies — against a handful
of stub headers and runs assertions on the build machine. It needs `gcc` and
`libmbedcrypto`; no ESP-IDF, no toolchain, no device.

```sh
./run.sh
```

## Why this exists, and what it deliberately does not do

The firmware had no tests at all, and the first thing worth testing arrived with the
management credential: a validator that must refuse a configuration with no
credential, and a hashing routine whose failure mode is silent — a wrong-but-plausible
hash still "works" until someone cannot log in, or until anyone can.

The alternative was an ESP-IDF Unity test app, which is the right tool for anything
touching NVS, the Wi-Fi stack, or FreeRTOS timing, and the wrong tool here: it needs a
device (or QEMU) in CI, which is a lot of machinery to assert that an 11-character
password is refused. So this covers the **pure** logic only, and the split is a
feature — a function that cannot be tested here is usually one whose logic is tangled
with the device, which is worth knowing.

Not covered, on purpose:

- **Persistence.** `nvs_*` is stubbed to "key not found", so `config_load()` returns
  board defaults and `config_save()` writes nowhere. Whether a credential actually
  survives a reboot is a bench check, not a host check.
- **Entropy.** `esp_fill_random` is a counter, deliberately: a test asserting two
  salts differ should not depend on luck.
- **The SHA accelerator.** The host's mbedtls computes the same PBKDF2-SHA256 the
  device does, but says nothing about how long it takes on a 240 MHz Xtensa — the
  number that decides whether the work factor is tolerable. That is measured on
  hardware.

## Layout

| file | what it is |
|---|---|
| `run.sh` | the whole build: one `cc` line and run |
| `test_main.c` | the assertions |
| `stubs.c` | ESP-IDF symbols the sources call (NVS, MAC, CRC, random) |
| `stubs/` | headers that shadow the ESP-IDF ones by include order |

The stub headers shadow ESP-IDF's purely through `-I` order, so the firmware sources
compile **unmodified**. There is no `#ifdef HOST_TEST` anywhere, and there should not
be: if a source ever needs one to build here, that is a sign its logic wants
extracting from its device dependencies, not a flag.
