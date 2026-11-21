#!/usr/bin/env bash
# Install or update the ondaire Home Assistant integration.
#
#   curl -fsSL https://ondaire.net/ondaire-hacs.sh | bash
#   curl -fsSL https://ondaire.net/ondaire-hacs.sh | bash -s -- --config /config --restart
#
# Run it on the machine that holds the Home Assistant config folder: the
# Terminal/SSH add-on on Home Assistant OS, the Docker host, or the host of a
# venv install (with sudo if the config belongs to another user).
#
# It finds the config folder (configuration.yaml plus .HA_VERSION or .storage),
# downloads ondaire-hacs.zip, checks it against the published .sha256, backs up
# an existing custom_components/ondaire to <config>/.ondaire-backup/, installs
# the new copy, and offers to restart Home Assistant (new Python files only load
# on a restart; reloading the integration is not enough).
#
# Options:
#   --config DIR    Home Assistant config folder (skips detection; or HA_CONFIG=DIR)
#   --restart       restart Home Assistant afterwards without asking
#   --no-restart    never restart
#   -h, --help      show this help
# Environment:
#   ONDAIRE_BASE    download host (default https://ondaire.net)
#   HA_URL, HA_TOKEN  restart through the REST API (a long-lived access token)
#                   when no local restart method is found
set -euo pipefail

BASE="${ONDAIRE_BASE:-https://ondaire.net}"
ZIP_URL="$BASE/assets/downloads/ondaire-hacs.zip"
CONFIG="${HA_CONFIG:-}"
RESTART="ask"

c_info=$'\033[36m'; c_ok=$'\033[32m'; c_warn=$'\033[33m'; c_err=$'\033[31m'; c_off=$'\033[0m'
say()  { printf '%s==>%s %s\n' "$c_info" "$c_off" "$*"; }
ok()   { printf '%s ✓%s %s\n' "$c_ok" "$c_off" "$*"; }
warn() { printf '%s !%s %s\n' "$c_warn" "$c_off" "$*" >&2; }
err()  { printf '%serror:%s %s\n' "$c_err" "$c_off" "$*" >&2; exit 1; }

# ask reads the TERMINAL, not stdin (stdin is this script under `curl | bash`).
# $2 is the Enter default ("y" or "n"); without a terminal it answers no, so an
# unattended run never restarts Home Assistant unless --restart was given.
ask() {
  local q="$1" def="${2:-n}" a="" hint='[y/N]'
  [ "$def" = y ] && hint='[Y/n]'
  { printf '%s %s ' "$q" "$hint" >/dev/tty; } 2>/dev/null || return 1
  read -r a </dev/tty || a=""
  [ -z "$a" ] && a="$def"
  case "$a" in [yY] | [yY][eE][sS]) return 0 ;; *) return 1 ;; esac
}

usage() {
  cat <<'USAGE'
Install or update the ondaire Home Assistant integration.

  curl -fsSL https://ondaire.net/ondaire-hacs.sh | bash -s -- [options]

  --config DIR    Home Assistant config folder (skips detection; or HA_CONFIG=DIR)
  --restart       restart Home Assistant afterwards without asking
  --no-restart    never restart
  -h, --help      show this help

  ONDAIRE_BASE=URL           download host (default https://ondaire.net)
  HA_URL=… HA_TOKEN=…        restart through the REST API when no local method exists
USAGE
  exit 0
}

while [ $# -gt 0 ]; do
  case "$1" in
    --config) [ $# -ge 2 ] || err "--config needs a folder"; CONFIG="$2"; shift ;;
    --config=*) CONFIG="${1#--config=}" ;;
    --restart) RESTART="yes" ;;
    --no-restart) RESTART="no" ;;
    -h | --help) usage ;;
    *) err "unknown option: $1 (try --help)" ;;
  esac
  shift
done

fetch() { # fetch URL OUTFILE
  if command -v curl >/dev/null 2>&1; then curl -fsSL -o "$2" "$1"
  elif command -v wget >/dev/null 2>&1; then wget -qO "$2" "$1"
  else err "need curl or wget"; fi
}

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1
  elif command -v shasum >/dev/null 2>&1; then shasum -a 256 "$1" | cut -d' ' -f1
  elif command -v python3 >/dev/null 2>&1; then
    python3 -c 'import hashlib,sys; print(hashlib.sha256(open(sys.argv[1],"rb").read()).hexdigest())' "$1"
  fi
}

is_ha_config() { # a real HA config folder, not e.g. an add-on's own /config
  [ -f "$1/configuration.yaml" ] && { [ -f "$1/.HA_VERSION" ] || [ -d "$1/.storage" ]; }
}

# --- 1. find the config folder ----------------------------------------------
DOCKER_NAME=""   # container whose /config is the chosen folder (restart target)

docker_ha_configs() { # prints "<host path> <container>" for HA containers
  command -v docker >/dev/null 2>&1 || return 0
  docker ps --format '{{.Names}} {{.Image}}' 2>/dev/null | while read -r name image; do
    case "$image" in *home-assistant* | *homeassistant*) ;; *) continue ;; esac
    src=$(docker inspect -f '{{range .Mounts}}{{if eq .Destination "/config"}}{{.Source}}{{end}}{{end}}' "$name" 2>/dev/null || true)
    [ -n "$src" ] && printf '%s %s\n' "$src" "$name"
  done
}

if [ -n "$CONFIG" ]; then
  CONFIG="${CONFIG%/}"
  is_ha_config "$CONFIG" || err "$CONFIG is not a Home Assistant config folder (no configuration.yaml with .HA_VERSION or .storage)"
else
  say "Looking for the Home Assistant config folder…"
  found=()
  for d in /config /homeassistant /usr/share/hassio/homeassistant \
           "${HOME:-/root}/.homeassistant" /root/.homeassistant \
           /home/homeassistant/.homeassistant /srv/homeassistant/config; do
    is_ha_config "$d" && found+=("$(cd "$d" && pwd -P)")
  done
  while read -r src name; do
    [ -n "${src:-}" ] && is_ha_config "$src" && found+=("$(cd "$src" && pwd -P)")
  done < <(docker_ha_configs)
  # de-duplicate (symlinks and bind mounts can name one folder twice)
  mapfile -t found < <(printf '%s\n' "${found[@]+"${found[@]}"}" | awk 'NF && !seen[$0]++')

  case "${#found[@]}" in
    0) err "no Home Assistant config folder found. Run this where HA's config lives (HA OS: the Terminal/SSH add-on), or pass --config DIR" ;;
    1) CONFIG="${found[0]}" ;;
    *)
      printf 'Found several Home Assistant config folders:\n' >/dev/tty 2>/dev/null ||
        err "several config folders found (${found[*]}); pass --config DIR"
      i=1; for d in "${found[@]}"; do printf '  %d) %s\n' "$i" "$d" >/dev/tty; i=$((i + 1)); done
      printf 'Which one? [1-%d] ' "${#found[@]}" >/dev/tty
      read -r pick </dev/tty || pick=""
      [[ "$pick" =~ ^[0-9]+$ ]] && [ "$pick" -ge 1 ] && [ "$pick" -le "${#found[@]}" ] || err "no folder chosen"
      CONFIG="${found[$((pick - 1))]}"
      ;;
  esac
fi
while read -r src name; do
  [ -n "${src:-}" ] && [ "$(cd "$src" 2>/dev/null && pwd -P)" = "$(cd "$CONFIG" && pwd -P)" ] && DOCKER_NAME="$name"
done < <(docker_ha_configs)

HA_VER=$(cat "$CONFIG/.HA_VERSION" 2>/dev/null || echo "unknown")
ok "config folder: $CONFIG (Home Assistant $HA_VER)"

CC="$CONFIG/custom_components"
TARGET="$CC/ondaire"
[ -w "$CONFIG" ] || err "no write access to $CONFIG; re-run with sudo"
if [ -e "$CC" ] && [ ! -d "$CC" ]; then err "$CC exists but is not a folder"; fi
if [ -d "$TARGET" ]; then
  if [ -f "$TARGET/manifest.json" ] && grep -q '"domain": *"ondaire"' "$TARGET/manifest.json"; then
    ok "existing install found: $TARGET (will be backed up)"
  else
    err "$TARGET exists but is not the ondaire integration; move it away first"
  fi
fi
if grep -qs 'ondaire' "$CONFIG/.storage/hacs.repositories" 2>/dev/null; then
  warn "HACS also tracks ondaire; HACS updates will overwrite this install (and vice versa)"
fi

# --- 2. download and verify ----------------------------------------------------
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
say "Downloading $ZIP_URL"
fetch "$ZIP_URL" "$TMP/ondaire-hacs.zip" || err "download failed"
if fetch "$ZIP_URL.sha256" "$TMP/zip.sha256" 2>/dev/null; then
  want=$(cut -d' ' -f1 <"$TMP/zip.sha256")
  have=$(sha256_of "$TMP/ondaire-hacs.zip")
  [ -n "$have" ] || err "no sha256 tool (sha256sum, shasum or python3) to verify the download"
  [ "$want" = "$have" ] || err "checksum mismatch (want $want, got $have)"
  ok "checksum verified"
else
  warn "no published checksum at $ZIP_URL.sha256; installing unverified"
fi

mkdir -p "$TMP/x"
if command -v unzip >/dev/null 2>&1; then
  unzip -q "$TMP/ondaire-hacs.zip" -d "$TMP/x"
elif command -v python3 >/dev/null 2>&1; then
  python3 -m zipfile -e "$TMP/ondaire-hacs.zip" "$TMP/x"
elif command -v busybox >/dev/null 2>&1; then
  busybox unzip -q "$TMP/ondaire-hacs.zip" -d "$TMP/x"
else
  err "need unzip or python3 to unpack the zip"
fi
[ -f "$TMP/x/ondaire/manifest.json" ] || err "unexpected zip layout (no ondaire/manifest.json)"
grep -q '"domain": *"ondaire"' "$TMP/x/ondaire/manifest.json" || err "zip does not contain the ondaire integration"

# --- 3. install ------------------------------------------------------------------
# Backups live OUTSIDE custom_components: HA would try to load a copy left there.
mkdir -p "$CC"
rm -rf "$TARGET.new"
cp -R "$TMP/x/ondaire" "$TARGET.new"
if [ "$(id -u)" = 0 ]; then # match the config folder's owner (venv installs)
  owner=$(stat -c '%u:%g' "$CONFIG" 2>/dev/null || true)
  [ -n "$owner" ] && chown -R "$owner" "$TARGET.new" "$CC" 2>/dev/null || true
fi
if [ -d "$TARGET" ]; then
  BK="$CONFIG/.ondaire-backup"
  mkdir -p "$BK"
  rm -rf "$BK/ondaire"
  mv "$TARGET" "$BK/ondaire"
  ok "previous version backed up to $BK/ondaire"
fi
mv "$TARGET.new" "$TARGET"
rm -rf "$TARGET/__pycache__"
ok "installed to $TARGET"

# --- 4. restart ----------------------------------------------------------------------
restart_method() {
  if command -v ha >/dev/null 2>&1 && ha core info >/dev/null 2>&1; then echo "ha"
  elif [ -n "$DOCKER_NAME" ]; then echo "docker"
  elif command -v systemctl >/dev/null 2>&1 &&
       unit=$(systemctl list-units --type=service --state=active --plain --no-legend 2>/dev/null |
              awk '{print $1}' | grep -E '^home-?assistant(@.*)?\.service$' | head -1) && [ -n "$unit" ]; then
    echo "systemd:$unit"
  elif [ -n "${HA_URL:-}" ] && [ -n "${HA_TOKEN:-}" ]; then echo "api"
  fi
}

do_restart() {
  case "$1" in
    ha) ha core restart ;;
    docker) docker restart "$DOCKER_NAME" >/dev/null ;;
    systemd:*) systemctl restart "${1#systemd:}" ;;
    api)
      curl -fsS -X POST -H "Authorization: Bearer $HA_TOKEN" -H 'Content-Type: application/json' \
        "${HA_URL%/}/api/services/homeassistant/restart" >/dev/null ;;
  esac
}

method=$(restart_method || true)
describe() {
  case "$1" in
    ha) echo "ha core restart" ;;
    docker) echo "docker restart $DOCKER_NAME" ;;
    systemd:*) echo "systemctl restart ${1#systemd:}" ;;
    api) echo "the REST API at $HA_URL" ;;
  esac
}

if [ "$RESTART" = no ]; then
  say "Done. Restart Home Assistant to load the new version."
elif [ -z "$method" ]; then
  say "Done. Restart Home Assistant to load the new version (Settings → System → Restart)."
  [ "$RESTART" = yes ] && warn "no way to restart from here; set HA_URL and HA_TOKEN to restart through the API"
elif [ "$RESTART" = yes ] || ask "Restart Home Assistant now via $(describe "$method")?" y; then
  say "Restarting Home Assistant ($(describe "$method"))…"
  do_restart "$method" || err "restart failed; restart Home Assistant yourself"
  ok "restart requested; Home Assistant will be back in a minute"
else
  say "Done. Restart Home Assistant to load the new version."
fi
