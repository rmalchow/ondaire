#!/usr/bin/env bash
# prepare-sd-card.sh - build a ready-to-boot Ondaire audio node SD card
#
# Writes Raspberry Pi OS Lite 64-bit to a micro SD card and pre-configures it:
#   * hostname, user (SSH key login), timezone, keyboard
#   * WiFi (SSID + password) and Ethernet DHCP via cloud-init
#   * HiFiBerry overlay in config.txt, onboard + HDMI audio disabled
#   * HiFiBerry card as ALSA default (/etc/asound.conf)
#   * Ondaire binary + systemd service, installed and started on first boot
#
# Usage:
#   ./prepare-sd-card.sh -d /dev/sdX -n kitchen-audio -N "Kitchen" -H dacplus
#   ./prepare-sd-card.sh --dry-run -n test-audio -N Test -H digi      # only generate files
#
# Options:
#   -d DEVICE     whole SD card device, e.g. /dev/sdb (NOT a partition)
#   -n HOSTNAME   hostname of the Pi, e.g. esszimmer-audio
#   -N NAME       Ondaire node name shown in the UI / Home Assistant, e.g. "Esszimmer"
#   -H HAT        HiFiBerry board, see list below (or use -o for a raw overlay name)
#   -o OVERLAY    raw dtoverlay name, overrides -H (e.g. hifiberry-dacplus-std)
#   -r ROLE       Ondaire role: playback (default) or master,playback
#   -u USER       login user name (asked if not given)
#   -s SSID       WiFi SSID (asked if not given)
#   -c COUNTRY    WiFi country code, e.g. DE, GB, US (asked; default from this computer's locale)
#   -t TIMEZONE   e.g. Europe/Berlin (asked; default: this computer's timezone)
#   -K LAYOUT     keyboard layout, e.g. de, us (asked; default: this computer's layout or us)
#   -k PUBKEY     SSH public key file (default: ~/.ssh/id_ed25519.pub, then ~/.ssh/id_rsa.pub)
#   -y            do not ask for confirmation before erasing the card
#   --dry-run     generate the cloud-init files only, no device needed, nothing written
#
# The script asks interactively for: login user, WiFi SSID, WiFi password, WiFi country,
# timezone, keyboard layout and the OS login password. It contains no personal defaults.
# Secrets are written only onto the SD card (and a 0700 temp dir that is deleted on exit);
# the OS password is stored as a SHA-512 crypt hash.
#
# HAT values (-H):
#   dacplus      DAC+ Pro / DAC+ (auto clock detect), also works for Amp2   -> hifiberry-dacplus
#   dacplus-std  DAC+ Standard, Amp2, Amp4                                 -> hifiberry-dacplus-std
#   dac          DAC+ Light, DAC+ Zero, MiniAmp, Beocreate                -> hifiberry-dac
#   digi         Digi+ (S/PDIF out)                                       -> hifiberry-digi
#   digi-pro     Digi+ Pro                                                -> hifiberry-digi-pro
#   amp          original AMP+ (TAS5713 chip)                             -> hifiberry-amp
#   amp3         Amp3                                                     -> hifiberry-amp3
#   amp100       Amp100                                                   -> hifiberry-amp100
#   dacplushd    DAC2 HD                                                  -> hifiberry-dacplushd
#
# Environment: ONDAIRE_URL (arm64 tarball), ONDAIRE_SHA256 (pin a build; default: the
# site's published checksum). Docs: docs/user/scenarios/raspberry-pi-hifiberry.md
#
# Requirements on this computer: rpi-imager, curl, xz, sha256sum, udisksctl, openssl,
# python3 + PyYAML. Flashing runs `sudo rpi-imager --cli`.
set -euo pipefail

# --- defaults -------------------------------------------------------------------------
ROLE=playback
SSID=""
LOGIN_USER=""
COUNTRY="" TZ_="" KBD=""
PUBKEY=""
ASSUME_YES=0
DRY_RUN=0
DEVICE="" HOSTNAME_="" NODE="" HAT="" OVERLAY=""
CACHE="${XDG_CACHE_HOME:-$HOME/.cache}/ondaire-sd"
IMG_URL="https://downloads.raspberrypi.com/raspios_lite_arm64_latest"
ONDAIRE_URL="${ONDAIRE_URL:-https://ondaire.net/assets/downloads/ondaire-linux-arm64.tar.gz}"
# Expected SHA-256 of the tarball. Empty = fetch the site's published checksum
# ($ONDAIRE_URL.sha256, the same value shown on https://ondaire.net/download.html).
# Set it to pin an exact build.
ONDAIRE_SHA256="${ONDAIRE_SHA256:-}"

say() { printf '\033[36m==>\033[0m %s\n' "$*"; }
die() { printf '\033[31merror:\033[0m %s\n' "$*" >&2; exit 1; }
usage() { sed -n '2,/^set -euo/p' "$0" | sed -e 's/^# \{0,1\}//' -e '/^set -euo/d'; exit "${1:-0}"; }

# --- arguments ------------------------------------------------------------------------
while [ $# -gt 0 ]; do
  case "$1" in
    -d) DEVICE="$2"; shift 2 ;;
    -n) HOSTNAME_="$2"; shift 2 ;;
    -N) NODE="$2"; shift 2 ;;
    -H) HAT="$2"; shift 2 ;;
    -o) OVERLAY="$2"; shift 2 ;;
    -r) ROLE="$2"; shift 2 ;;
    -s) SSID="$2"; shift 2 ;;
    -u) LOGIN_USER="$2"; shift 2 ;;
    -c) COUNTRY="$2"; shift 2 ;;
    -t) TZ_="$2"; shift 2 ;;
    -K) KBD="$2"; shift 2 ;;
    -k) PUBKEY="$2"; shift 2 ;;
    -y) ASSUME_YES=1; shift ;;
    --dry-run) DRY_RUN=1; shift ;;
    -h|--help) usage 0 ;;
    *) echo "unknown option: $1" >&2; usage 1 ;;
  esac
done

[ -n "$HOSTNAME_" ] || die "missing -n HOSTNAME"
[ -n "$NODE" ] || die "missing -N NODE_NAME"
[[ "$HOSTNAME_" =~ ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$ ]] || die "invalid hostname: $HOSTNAME_"
case "$ROLE" in playback|master,playback) ;; *) die "role must be playback or master,playback" ;; esac
if [ -z "$OVERLAY" ]; then
  case "$HAT" in
    dacplus)     OVERLAY=hifiberry-dacplus ;;
    dacplus-std) OVERLAY=hifiberry-dacplus-std ;;
    dac)         OVERLAY=hifiberry-dac ;;
    digi)        OVERLAY=hifiberry-digi ;;
    digi-pro)    OVERLAY=hifiberry-digi-pro ;;
    amp)         OVERLAY=hifiberry-amp ;;
    amp3)        OVERLAY=hifiberry-amp3 ;;
    amp100)      OVERLAY=hifiberry-amp100 ;;
    dacplushd)   OVERLAY=hifiberry-dacplushd ;;
    "") die "missing -H HAT (or -o OVERLAY)" ;;
    *) die "unknown HAT '$HAT' (see --help, or pass -o <overlay>)" ;;
  esac
fi
if [ -z "$PUBKEY" ]; then
  for k in "$HOME/.ssh/id_ed25519.pub" "$HOME/.ssh/id_rsa.pub"; do [ -r "$k" ] && { PUBKEY="$k"; break; }; done
fi
[ -n "$PUBKEY" ] && [ -r "$PUBKEY" ] || die "no SSH public key found - create one with ssh-keygen -t ed25519, or pass -k <file.pub>"
for c in curl xz sha256sum python3 openssl; do command -v "$c" >/dev/null || die "need $c"; done
python3 -c 'import yaml' 2>/dev/null || die "need python3 PyYAML (dnf install python3-pyyaml)"
if [ "$DRY_RUN" = 0 ]; then
  for c in rpi-imager udisksctl lsblk sudo; do command -v "$c" >/dev/null || die "need $c"; done
fi

WORK="$(mktemp -d)"; chmod 700 "$WORK"
trap 'rm -rf "$WORK"' EXIT

# --- device safety checks -------------------------------------------------------------
partitions() { lsblk -lnpo NAME,TYPE "$DEVICE" | awk '$2=="part"{print $1}'; }
if [ "$DRY_RUN" = 0 ]; then
  [ -n "$DEVICE" ] || die "missing -d DEVICE"
  [ -b "$DEVICE" ] || die "$DEVICE is not a block device"
  [ "$(lsblk -dno TYPE "$DEVICE")" = disk ] || die "$DEVICE is not a whole disk (give /dev/sdX, not /dev/sdX1)"
  [ "$(lsblk -dno RM "$DEVICE" | tr -d ' ')" = 1 ] || die "$DEVICE is not a removable device - refusing"
  case "$(lsblk -dno TRAN "$DEVICE" | tr -d ' ')" in usb|mmc|"") ;; *) die "$DEVICE is not USB/MMC - refusing" ;; esac
  size=$(lsblk -bdno SIZE "$DEVICE")
  [ "$size" -gt 0 ] || die "$DEVICE has size 0 (empty card slot?)"
  [ "$size" -lt $((512 * 1024 ** 3)) ] || die "$DEVICE is larger than 512 GB - refusing"
  if lsblk -lno MOUNTPOINTS "$DEVICE" | grep -qE '^/(boot|home)?$'; then die "$DEVICE holds a system mount - refusing"; fi
fi

# --- show what was on the card before (useful to identify the HAT) ---------------------
if [ "$DRY_RUN" = 0 ]; then
  boot="$(partitions | head -1 || true)"
  if [ -n "$boot" ] && [ "$(lsblk -no FSTYPE "$boot")" = vfat ]; then
    mnt="$(lsblk -no MOUNTPOINTS "$boot" | head -1)"
    if [ -z "$mnt" ]; then udisksctl mount -b "$boot" -o ro >/dev/null 2>&1 || true; mnt="$(lsblk -no MOUNTPOINTS "$boot" | head -1)"; fi
    if [ -n "$mnt" ]; then
      say "Old config on the card: hostname=$(grep -m1 '^hostname:' "$mnt/user-data" 2>/dev/null | cut -d' ' -f2-)," \
          "HiFiBerry overlay(s): $(grep -hE '^dtoverlay=hifiberry' "$mnt/config.txt" 2>/dev/null | tr '\n' ' ')"
    fi
  fi
fi

# --- interactive questions: WiFi + OS password ------------------------------------------
# ask_secret VAR PROMPT MINLEN - hidden input, asked twice, must match
ask_secret() {
  local a b
  while :; do
    read -rsp "$2: " a </dev/tty; echo >/dev/tty
    read -rsp "Repeat: " b </dev/tty; echo >/dev/tty
    if [ "$a" != "$b" ]; then echo "  do not match, try again" >/dev/tty; continue; fi
    if [ ${#a} -lt "$3" ]; then echo "  at least $3 characters, try again" >/dev/tty; continue; fi
    printf -v "$1" '%s' "$a"; return
  done
}
# ask_value VAR PROMPT DEFAULT - visible input, re-asks until non-empty
ask_value() {
  local a
  while :; do
    if [ -n "$3" ]; then read -rp "$2 [$3]: " a </dev/tty; a="${a:-$3}"; else read -rp "$2: " a </dev/tty; fi
    [ -n "$a" ] && { printf -v "$1" '%s' "$a"; return; }
  done
}
host_country() { local l="${LC_ALL:-${LANG:-}}"; l="${l%%.*}"; [[ "$l" == *_* ]] && echo "${l##*_}"; }
host_tz() { timedatectl show -p Timezone --value 2>/dev/null || readlink /etc/localtime 2>/dev/null | sed 's|.*/zoneinfo/||'; }
host_kbd() { localectl status 2>/dev/null | awk -F': *' '/X11 Layout/{print $2; exit}'; }

[ -n "$LOGIN_USER" ] || ask_value LOGIN_USER "Login user name on the Pi" ""
[[ "$LOGIN_USER" =~ ^[a-z_][a-z0-9_-]{0,31}$ ]] || die "invalid user name: $LOGIN_USER"
[ -n "$SSID" ] || ask_value SSID "WiFi SSID" ""
[ -n "$COUNTRY" ] || ask_value COUNTRY "WiFi country code (2 letters)" "$(host_country)"
COUNTRY="${COUNTRY^^}"; [[ "$COUNTRY" =~ ^[A-Z]{2}$ ]] || die "invalid country code: $COUNTRY"
[ -n "$TZ_" ] || ask_value TZ_ "Timezone" "$(host_tz)"
[ -n "$KBD" ] || ask_value KBD "Keyboard layout" "$(host_kbd)"; KBD="${KBD:-us}"
ask_secret PSK "WiFi password for '$SSID'" 8
ask_secret OSPW "OS password for user '$LOGIN_USER' (console/sudo; SSH uses your key)" 1
PWHASH="$(printf '%s' "$OSPW" | openssl passwd -6 -stdin)"; unset OSPW

# --- downloads (cached) --------------------------------------------------------------------
mkdir -p "$CACHE"
say "Resolving latest Raspberry Pi OS Lite 64-bit"
img_url="$(curl -fsSIL -o /dev/null -w '%{url_effective}' "$IMG_URL")"
IMG="$CACHE/$(basename "$img_url")"
if [ ! -f "$IMG" ]; then say "Downloading $(basename "$IMG")"; curl -fL --progress-bar -o "$IMG.part" "$img_url"; mv "$IMG.part" "$IMG"; fi
curl -fsSL -o "$IMG.sha256" "$img_url.sha256"
(cd "$CACHE" && sha256sum -c "$(basename "$IMG").sha256") || die "image checksum mismatch - delete $IMG and retry"

TARBALL="$CACHE/ondaire-linux-arm64.tar.gz"
if [ -z "$ONDAIRE_SHA256" ]; then
  ONDAIRE_SHA256="$(curl -fsSL "$ONDAIRE_URL.sha256" | awk '{print $1}')" || true
  [[ "$ONDAIRE_SHA256" =~ ^[0-9a-f]{64}$ ]] ||
    die "could not fetch $ONDAIRE_URL.sha256 - set ONDAIRE_SHA256 from https://ondaire.net/download.html"
fi
if [ ! -f "$TARBALL" ] || ! echo "$ONDAIRE_SHA256  $TARBALL" | sha256sum -c --status -; then
  say "Downloading Ondaire"; curl -fsSL -o "$TARBALL" "$ONDAIRE_URL"
fi
echo "$ONDAIRE_SHA256  $TARBALL" | sha256sum -c - ||
  die "Ondaire checksum mismatch - delete $TARBALL and retry, or check ONDAIRE_SHA256 against https://ondaire.net/download.html"

# --- cloud-init files ------------------------------------------------------------------------
say "Generating cloud-init config for $HOSTNAME_ (node '$NODE', role $ROLE, overlay $OVERLAY)"
HOSTNAME_="$HOSTNAME_" NODE="$NODE" ROLE="$ROLE" SSID="$SSID" PSK="$PSK" PWHASH="$PWHASH" \
LOGIN_USER="$LOGIN_USER" PUBKEY="$PUBKEY" SHA="$ONDAIRE_SHA256" OUT="$WORK" \
COUNTRY="$COUNTRY" TZ_="$TZ_" KBD="$KBD" python3 - <<'PY'
import os, yaml
e = os.environ
unit = f'''[Unit]
Description=ondaire - synchronized multiroom audio
After=network-online.target sound.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/lib/ondaire/ondaire --data /var/lib/ondaire --role {e["ROLE"]} --name "{e["NODE"]}"
WorkingDirectory=/usr/local/lib/ondaire
Environment=HOME=/var/lib/ondaire
Environment=XDG_CONFIG_HOME=/var/lib/ondaire
SupplementaryGroups=audio
Restart=on-failure
RestartSec=2

[Install]
WantedBy=multi-user.target
'''
installer = f'''#!/bin/bash
# Installs the ondaire binary placed on the boot partition when the card was prepared.
set -euo pipefail
SRC=/boot/firmware/ondaire-linux-arm64.tar.gz
echo "{e["SHA"]}  $SRC" | sha256sum -c -
tmp=$(mktemp -d)
tar -xzf "$SRC" -C "$tmp"
install -d /usr/local/lib/ondaire /var/lib/ondaire
install -m 0755 "$tmp/ondaire" /usr/local/lib/ondaire/ondaire
ln -sf /usr/local/lib/ondaire/ondaire /usr/local/bin/ondaire
rm -rf "$tmp" "$SRC"
systemctl daemon-reload
systemctl enable --now ondaire.service
'''
asound = '''# HiFiBerry card as default ALSA device (plug = automatic format/rate conversion)
pcm.!default {
  type plug
  slave.pcm "hw:sndrpihifiberry"
}
ctl.!default {
  type hw
  card sndrpihifiberry
}
'''
ud = {
    'hostname': e['HOSTNAME_'], 'manage_etc_hosts': True, 'timezone': e['TZ_'],
    'keyboard': {'model': 'pc105', 'layout': e['KBD']},
    'apt': {'preserve_sources_list': True},
    'package_update': True, 'packages': ['libopus0', 'alsa-utils'],
    'users': [{'name': e['LOGIN_USER'],
               'groups': 'users,adm,dialout,audio,netdev,video,plugdev,cdrom,games,input,gpio,spi,i2c,render,sudo',
               'shell': '/bin/bash', 'lock_passwd': False, 'passwd': e['PWHASH'],
               'ssh_authorized_keys': [open(e['PUBKEY']).read().strip()]}],
    'enable_ssh': True, 'ssh_pwauth': False,
    'write_files': [
        {'path': '/etc/asound.conf', 'permissions': '0644', 'content': asound},
        {'path': '/etc/systemd/system/ondaire.service', 'permissions': '0644', 'content': unit},
        {'path': '/usr/local/sbin/install-ondaire.sh', 'permissions': '0755', 'content': installer}],
    'runcmd': [['/usr/local/sbin/install-ondaire.sh']],
}
nc = {'network': {'version': 2,
                  'ethernets': {'eth0': {'dhcp4': True, 'dhcp6': True, 'optional': True}},
                  'wifis': {'wlan0': {'dhcp4': True, 'regulatory-domain': e['COUNTRY'], 'optional': True,
                                      'access-points': {e['SSID']: {'password': e['PSK']}}}}}}
os.umask(0o077)
with open(os.path.join(e['OUT'], 'user-data'), 'w') as f:
    f.write('#cloud-config\n' + yaml.safe_dump(ud, sort_keys=False, allow_unicode=True, width=200))
with open(os.path.join(e['OUT'], 'network-config'), 'w') as f:
    f.write(yaml.safe_dump(nc, sort_keys=False, width=200))
PY

if [ "$DRY_RUN" = 1 ]; then
  out="./dry-run-$HOSTNAME_"; mkdir -p "$out"; chmod 700 "$out"
  cp "$WORK/user-data" "$out/"
  sed -E 's/(password: ).*/\1<redacted>/' "$WORK/network-config" > "$out/network-config.redacted"
  say "Dry run: cloud-init written to $out (network-config with the WiFi password redacted). Nothing flashed."
  exit 0
fi

# --- flash -------------------------------------------------------------------------------------
lsblk -o NAME,SIZE,TRAN,RM,MODEL,FSTYPE,LABEL "$DEVICE"
if [ "$ASSUME_YES" = 0 ]; then
  read -rp "ERASE $DEVICE and write $HOSTNAME_? Type the hostname to confirm: " ans </dev/tty
  [ "$ans" = "$HOSTNAME_" ] || die "aborted"
fi
for p in $(partitions); do udisksctl unmount -b "$p" >/dev/null 2>&1 || true; done
say "Flashing (sudo rpi-imager --cli) - this takes a few minutes"
sudo rpi-imager --cli --disable-eject \
  --cloudinit-userdata "$WORK/user-data" --cloudinit-networkconfig "$WORK/network-config" \
  "$IMG" "$DEVICE"

# --- post-flash: config.txt + Ondaire binary on the boot partition -------------------------
command -v udevadm >/dev/null && udevadm settle || sleep 3
BOOT="$(partitions | head -1)"
[ "$(lsblk -no LABEL "$BOOT")" = bootfs ] || die "boot partition not found after flashing"
udisksctl mount -b "$BOOT" >/dev/null
MNT="$(lsblk -no MOUNTPOINTS "$BOOT" | head -1)"
CFG="$MNT/config.txt"
say "Configuring $CFG for $OVERLAY"
sed -i -E 's/^dtparam=audio=on$/dtparam=audio=off/; s/^dtoverlay=vc4-kms-v3d$/dtoverlay=vc4-kms-v3d,noaudio/' "$CFG"
grep -qx 'dtparam=audio=off' "$CFG" || echo 'dtparam=audio=off' >> "$CFG"
printf '\n# HiFiBerry (onboard and HDMI audio disabled above)\n[all]\ndtoverlay=%s\n' "$OVERLAY" >> "$CFG"
cp "$TARBALL" "$MNT/"

say "Verifying"
echo "$ONDAIRE_SHA256  $MNT/ondaire-linux-arm64.tar.gz" | sha256sum -c -
python3 -c "import sys,yaml; a,b=(yaml.safe_load(open(f)) for f in sys.argv[1:3]); sys.exit(0 if a==b else 'user-data on card differs')" "$WORK/user-data" "$MNT/user-data"
cmp -s "$WORK/network-config" "$MNT/network-config" || die "network-config on card differs"
grep -E "^dtparam=audio|^dtoverlay=(vc4|hifiberry)" "$CFG"

sync
udisksctl unmount -b "$BOOT" >/dev/null
udisksctl power-off -b "$DEVICE" || true
say "Done: $HOSTNAME_ is ready. Insert the card and boot; first boot takes a few minutes (needs internet)."
say "Check:  ssh $LOGIN_USER@$HOSTNAME_.<domain> 'aplay -l; systemctl status ondaire --no-pager'"
