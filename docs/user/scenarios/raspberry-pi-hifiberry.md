# Setup: Raspberry Pi + HiFiBerry player

> **You are here:** [User Guide](../README.md) › Scenarios › [Raspberry Pi player](raspberry-pi.md) › **HiFiBerry variant**
> Other setups: [NAS / server master](nas-master.md) · [Desktop / laptop](desktop.md) · [ESP32 node (in dev)](esp32.md)

## What this is, and why

The [Raspberry Pi player](raspberry-pi.md) with a **HiFiBerry** sound card (a DAC
or amplifier board, called a HAT, that plugs onto the Pi's pin header) as its
output, instead of the 3.5 mm jack or a USB DAC. With an amp board (Amp2, Amp4,
MiniAmp, …) the Pi drives passive speakers directly. You get one small box per room
with a proper DAC and no extra amplifier.

Everything about ondaire itself is the same as on any Pi: it runs as a
**playback** node (it only plays what a master sends it), finds the cluster over
mDNS (local network discovery) and shows up in the web UI and in Home Assistant.
What this page adds is the HiFiBerry part: picking the right `dtoverlay` (the
`config.txt` line that loads the board's driver), switching off the Pi's own
audio, and making the HiFiBerry the default ALSA device. There are two ways to
set it up:

- **[The script](#1-quick-way-the-script)** builds a ready-to-boot SD card in one go.
- **[By hand](#2-manual-way)** does the same steps one at a time.

You still need at least one **master** node on the network (it runs the web UI
and the library), e.g. a [NAS](nas-master.md) or a [desktop](desktop.md). The
script can make the Pi a master too (`-r master,playback`).

---

## 1. Quick way: the script

[`scripts/prepare-sd-card.sh`](../../../scripts/prepare-sd-card.sh) runs on a
Linux PC with an SD card reader:

```bash
curl -fLO https://gitlab.rand0m.me/share/ondaire/-/raw/main/scripts/prepare-sd-card.sh
chmod +x prepare-sd-card.sh
lsblk -o NAME,SIZE,TRAN,RM,MODEL,LABEL      # find the card, e.g. /dev/sdb (RM=1, usb)
./prepare-sd-card.sh -d /dev/sdb -n kitchen-audio -N "Kitchen" -H dacplus
```

Here `-n` is the Pi's hostname, `-N` the room name shown in the ondaire UI, and
`-H` the board ([table below](#23-overlay-per-board)).

The script:

1. Checks that the device is a removable USB/MMC disk under 512 GB with no
   system partition mounted, so it can't wipe your PC's own disk.
2. Shows what was on the card before (hostname and HiFiBerry overlay). This
   helps when you re-flash a Pi and don't remember which board it has.
3. **Asks** for the login user name, WiFi SSID, WiFi password, WiFi country code,
   timezone, keyboard layout and the OS password. Passwords are hidden and entered
   twice. Country, timezone and keyboard default to this computer's settings.
   The OS password is stored only as a SHA-512 hash, and SSH login is key-only.
4. Downloads the latest Raspberry Pi OS Lite 64-bit and the ondaire arm64 build
   into `~/.cache/ondaire-sd`, and checks both SHA-256 checksums. The ondaire
   checksum comes from the website (`ondaire-linux-arm64.tar.gz.sha256`, the same
   value shown on the [download page](https://ondaire.net/download.html)). Set
   `ONDAIRE_SHA256=<hash>` to pin a specific build instead.
5. Generates the cloud-init files `user-data` and `network-config`. Raspberry Pi
   OS applies them on first boot: user, SSH key, WiFi, packages, and installing
   and starting ondaire.
6. Asks you to type the hostname to confirm, then flashes with
   `sudo rpi-imager --cli` (sudo asks for your password).
7. Edits `config.txt` (HiFiBerry overlay on, onboard and HDMI audio off) and copies
   the ondaire archive onto the boot partition.
8. Checks the card against what it generated, then unmounts and ejects it.

Options: `-H` board (see [table](#23-overlay-per-board)) or `-o <overlay>` for a
raw overlay name, `-r master,playback` for a master node, `-u` user, `-s` SSID,
`-c` country, `-t` timezone, `-K` keyboard layout (each one skips its question),
`-k` SSH public key file, `-y` skip the confirmation, and `--dry-run` to only
generate the cloud-init files without a card (the WiFi password is redacted in the
copy it writes). `./prepare-sd-card.sh --help` shows everything.

Requirements on the PC: `rpi-imager`, `curl`, `xz`, `sha256sum`, `udisksctl`,
`openssl`, and `python3` with PyYAML (`dnf install python3-pyyaml` /
`apt install python3-yaml`).

Then insert the card, power the Pi and [check it](#28-check). The first boot takes
a few minutes and needs internet.

---

## 2. Manual way

### 2.1 Requirements

- Raspberry Pi 3, 4, 5 or Zero 2. ondaire needs **64-bit**; the Pi 1 and the
  original Zero do not work.
- micro SD card, 8 GB or more
- On the PC: Raspberry Pi Imager (`rpi-imager`), or `xz` and `dd`

### 2.2 Find out which HiFiBerry is on the Pi

If the card already has a working system, look at it before you overwrite it:

```bash
lsblk -o NAME,SIZE,TRAN,RM,LABEL          # card is e.g. /dev/sdb, partitions bootfs + rootfs
udisksctl mount -b /dev/sdb1 -o ro        # boot partition
udisksctl mount -b /dev/sdb2 -o ro        # root partition
grep -E '^dtoverlay=hifiberry' /run/media/$USER/bootfs/config.txt
grep -E "name '" /run/media/$USER/rootfs/var/lib/alsa/asound.state | sort -u
```

- The `dtoverlay=hifiberry-…` line is the driver that was loaded.
- The mixer controls in `asound.state` show which chip actually answered:

| Controls in asound.state | Chip | Boards |
|---|---|---|
| `Digital Playback Volume`, `Analogue Playback Boost Volume`, `DSP Program`, `Auto Mute …` | TI PCM512x | DAC+ Standard/Pro, **Amp2**, Amp4 |
| `Master Playback Volume`, `Channel 1/2 …` | TI TAS5713 | original **AMP+** |
| only IEC958 controls | WM8804 | Digi+ / Digi+ Pro |

To be completely sure, read the chip names printed on the board.

On a running Pi, `aplay -l` lists the card (`sndrpihifiberry`), and
`dmesg | grep -i -e hifiberry -e pcm512x -e tas5713` shows the driver.

### 2.3 Overlay per board

| Board | `dtoverlay=` | script `-H` |
|---|---|---|
| DAC+ Pro, DAC+ (auto-detects the clock), also works for Amp2 | `hifiberry-dacplus` | `dacplus` |
| DAC+ Standard, Amp2, Amp4 | `hifiberry-dacplus-std` | `dacplus-std` |
| DAC+ Light, DAC+ Zero, MiniAmp, Beocreate | `hifiberry-dac` | `dac` |
| Digi+ | `hifiberry-digi` | `digi` |
| Digi+ Pro | `hifiberry-digi-pro` | `digi-pro` |
| AMP+ (original, TAS5713) | `hifiberry-amp` | `amp` |
| Amp3 | `hifiberry-amp3` | `amp3` |
| Amp100 | `hifiberry-amp100` | `amp100` |
| DAC2 HD | `hifiberry-dacplushd` | `dacplushd` |

If in doubt, check HiFiBerry's own overlay list for the board.

### 2.4 Write the OS

1. Start **Raspberry Pi Imager**.
2. Device: your Pi model. OS: *Raspberry Pi OS (other) → Raspberry Pi OS Lite
   (64-bit)*. Storage: the SD card. **Check the size** to make sure it is the
   card and not one of your disks.
3. *Edit settings / Customisation*:
   - Hostname: e.g. `kitchen-audio`
   - User name + password
   - WiFi: SSID + password, WiFi country
   - Locale: timezone, keyboard layout
   - Services: enable SSH, *Allow public-key authentication only*, paste your
     public key (e.g. `~/.ssh/id_ed25519.pub`)
4. Write. Imager stores these settings as cloud-init files (`user-data`,
   `network-config`) on the boot partition.

From the command line instead (same result; `prepare-sd-card.sh --dry-run`
can generate the `user-data`/`network-config` files):

```bash
sudo rpi-imager --cli --disable-eject \
  --cloudinit-userdata user-data --cloudinit-networkconfig network-config \
  2026-10-06-raspios-trixie-arm64-lite.img.xz /dev/sdX
```

### 2.5 Enable the HiFiBerry (before the first boot)

Mount the boot partition (`bootfs`) again and edit `config.txt`:

```ini
# change
dtparam=audio=on            ->  dtparam=audio=off
dtoverlay=vc4-kms-v3d       ->  dtoverlay=vc4-kms-v3d,noaudio

# append at the end, below [all]
dtoverlay=hifiberry-dacplus     # the overlay for your board, see 2.3
```

This switches off the Pi's own headphone and HDMI audio, so the HiFiBerry is the
only (and therefore default) sound card. On a Pi that is already running, edit
`/boot/firmware/config.txt` and **reboot**.

### 2.6 First boot

Insert the card and power the Pi. The first boot takes a few minutes: it grows
the root partition to the card size, applies the cloud-init settings and joins
the WiFi. Then:

```bash
ssh <user>@<hostname>.<your-domain>
sudo apt update && sudo apt install -y libopus0 alsa-utils
aplay -l                                   # must list: card N: sndrpihifiberry
```

`libopus0` is needed for opus playback (the default codec); see the
[download page](https://ondaire.net/download.html) note.

Make the HiFiBerry the default ALSA device. This refers to the card by name, so
the card number doesn't matter:

```bash
sudo tee /etc/asound.conf >/dev/null <<'EOF'
pcm.!default {
  type plug
  slave.pcm "hw:sndrpihifiberry"
}
ctl.!default {
  type hw
  card sndrpihifiberry
}
EOF
speaker-test -c2 -t wav -l1                # a voice says "front left / front right"
```

### 2.7 Install ondaire

**Option A, installer (interactive):**

```bash
curl -fsSL https://ondaire.net/get.sh | sudo bash
```

Answers for a room speaker: web UI on this node → **No** (role `playback`). Start
at boot → **Yes**. Node name → e.g. `Kitchen`. Harden → optional (logs go to RAM,
swap off, avahi off).

**Option B, by hand (what the script does):**

```bash
curl -fLO https://ondaire.net/assets/downloads/ondaire-linux-arm64.tar.gz
curl -fLO https://ondaire.net/assets/downloads/ondaire-linux-arm64.tar.gz.sha256
sha256sum -c ondaire-linux-arm64.tar.gz.sha256
tar -xzf ondaire-linux-arm64.tar.gz
sudo install -d /usr/local/lib/ondaire /var/lib/ondaire
sudo install -m 0755 ondaire /usr/local/lib/ondaire/ondaire
sudo ln -sf /usr/local/lib/ondaire/ondaire /usr/local/bin/ondaire
```

`/etc/systemd/system/ondaire.service`:

```ini
[Unit]
Description=ondaire - synchronized multiroom audio
After=network-online.target sound.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/lib/ondaire/ondaire --data /var/lib/ondaire --role playback --name "Kitchen"
WorkingDirectory=/usr/local/lib/ondaire
Environment=HOME=/var/lib/ondaire
Environment=XDG_CONFIG_HOME=/var/lib/ondaire
SupplementaryGroups=audio
Restart=on-failure
RestartSec=2

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now ondaire
journalctl -u ondaire -f
```

`--role master,playback` instead makes the node a master with the web UI on
`http://<host>:8080` (see [roles](../config-reference.md#3-roles)). Keep
`/var/lib/ondaire`: it holds `node.json` with the node's ID. If that file is
lost, the node registers as a new, duplicate node.

### 2.8 Check

```bash
aplay -l                          # sndrpihifiberry present
systemctl status ondaire --no-pager
journalctl -u ondaire -b --no-pager | tail -30
```

The node then appears in the master's web UI and as a `media_player` in
[Home Assistant](../../home_assistant/README.md). Use the **♪ test tone** button in
the node's settings to hear it, and see
[Picking the right output & tuning sync](raspberry-pi.md#picking-the-right-output--tuning-sync)
for buffer and delay tuning, which works the same as on any Pi.

---

## Troubleshooting

| Problem | Check |
|---|---|
| No `sndrpihifiberry` in `aplay -l` | Wrong overlay for the board ([2.2](#22-find-out-which-hifiberry-is-on-the-pi)/[2.3](#23-overlay-per-board)), HAT not seated, `config.txt` not saved before boot |
| No sound with `-std` or with the plain overlay | DAC+ Pro / Amp2 boards differ in clocking: try `hifiberry-dacplus` ↔ `hifiberry-dacplus-std` |
| Pi not on WiFi | `network-config` on the boot partition (SSID/password, `regulatory-domain` = your country code); Ethernet with DHCP also works |
| SSH asks for a password and fails | Only key login is allowed (`ssh_pwauth: false`); use the key whose `.pub` was put on the card |
| Node shows up twice in ondaire | `/var/lib/ondaire/node.json` was lost or the card was cloned; give each node its own card/ID |
| Digi+: no sound | It is digital-only (coax/optical S/PDIF), so the receiver must be on the matching input |
| ondaire checksum mismatch in the script | Delete `~/.cache/ondaire-sd/ondaire-linux-arm64.tar.gz` and retry; if you set `ONDAIRE_SHA256`, it must match the current [download page](https://ondaire.net/download.html) |

---

**See also:** [Raspberry Pi player](raspberry-pi.md) ·
[Configuration Reference](../config-reference.md) · [Debugging](../debugging.md)
