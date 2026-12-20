#!/bin/sh
# Shared helpers for the staging and promotion scripts. Sourced, not run.
# Config comes from the environment (set by the calling workflow):
#   FORGEJO    base URL, default https://git.rand0m.me
#   OWNER      owner of the repos and packages, default share
#   REG_USER / REG_TOKEN   package and image write credentials
set -eu

FORGEJO=${FORGEJO:-https://git.rand0m.me}
OWNER=${OWNER:-share}

# step "1/6 title" prints a readable heading; the Forgejo log shows it as a group.
step() { printf '\n== %s\n' "$*"; }
info() { printf '   %s\n' "$*"; }
die()  { printf 'FAILED: %s\n' "$*" >&2; exit 1; }

# pkg_url <project> <version> <file>: a generic-package file on the registry.
pkg_url() { printf '%s/api/packages/%s/generic/%s/%s/%s' "$FORGEJO" "$OWNER" "$1" "$2" "$3"; }

# pkg_put <project> <version> <file>: upload a local file as a package file.
pkg_put() {
  curl -fsS -u "$REG_USER:$REG_TOKEN" -X PUT --upload-file "$3" "$(pkg_url "$1" "$2" "$(basename "$3")")" >/dev/null
}

# image_digest <ref>: the content digest of a pushed image (sha256:...).
image_digest() {
  docker buildx imagetools inspect "$1" --format '{{json .Manifest.Digest}}' | tr -d '"'
}
