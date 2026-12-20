#!/bin/sh
# The main build of one commit: the two images (pushed under the short hash, to Harbor), the
# release files (binary tarballs, Home Assistant zip, SHA256SUMS), then stage.sh uploads them with manifest.json.
#
# Runs in the ci-ondaire image with no docker daemon: buildah builds the images (rootless, vfs storage, chroot
# isolation), crane and the docker login read the registry credentials. linux/amd64 only.
#
# Run from the checkout, with bin/ holding the linux binaries and fw/firmware/ the firmware images.
# Env: GITHUB_SHA, RUN_ID, REG_USER, REG_TOKEN, HARBOR_USER, HARBOR_PASSWORD.
. "$(dirname "$0")/lib.sh"

sha=${GITHUB_SHA:?}
sha8=$(printf '%s' "$sha" | cut -c1-8)
root=$PWD
: "${HARBOR_USER:?HARBOR_USER is not set}"

login_all

step "release files: binary tarballs, Home Assistant zip, SHA256SUMS"
rm -rf dist && mkdir dist
for b in bin/ondaire-linux-*; do
  arch=${b#bin/ondaire-linux-}
  t=$(mktemp -d); cp "$b" "$t/ondaire"; chmod 755 "$t/ondaire"
  tar -C "$t" -czf "dist/ondaire-linux-$arch.tar.gz" ondaire; rm -rf "$t"
  info "dist/ondaire-linux-$arch.tar.gz"
done
# The zip holds only the ondaire/ folder: it unpacks into <config>/custom_components/.
(cd integrations/homeassistant/custom_components && zip -qr "$root/dist/ondaire-hacs.zip" ondaire -x '*/__pycache__/*')
(cd dist && sha256sum ondaire-hacs.zip > ondaire-hacs.zip.sha256 && sha256sum ondaire-linux-*.tar.gz ondaire-hacs.zip > SHA256SUMS)
info "dist/ondaire-hacs.zip"

# build_push <dockerfile> <context> <name> [build args...]: one build with buildah, pushed to Harbor
# under the short hash and main.
build_push() {
  df=$1; ctx=$2; name=$3; shift 3
  step "image harbor.rand0m.me/public/$name:$sha8"
  buildah --storage-driver vfs bud --isolation chroot --build-arg TARGETARCH=amd64 \
    -f "$df" -t "harbor.rand0m.me/public/$name:$sha8" -t "harbor.rand0m.me/public/$name:main" "$@" "$ctx"
  for tag in "$sha8" main; do
    buildah --storage-driver vfs push --creds "$HARBOR_USER:$HARBOR_PASSWORD" \
      "harbor.rand0m.me/public/$name:$tag" "docker://harbor.rand0m.me/public/$name:$tag" >/dev/null
  done
}
build_push docker/Dockerfile . ondaire

step "firmware: the boards built in this job"
mkdir -p site/src/assets/firmware
for f in fw/firmware/ondaire-fw-*.bin fw/firmware/ondaire-app-*.bin; do
  [ -f "$f" ] || die "missing $f"
  cp "$f" dist/
  cp "$f" site/src/assets/firmware/
  info "$(basename "$f")"
done

step "site files, then the site image"
mkdir -p site/src/assets/downloads
cp dist/*.tar.gz dist/ondaire-hacs.zip dist/ondaire-hacs.zip.sha256 site/src/assets/downloads/
cp scripts/get.sh site/get.sh
cp scripts/ondaire-hacs.sh site/ondaire-hacs.sh
build_push site/Dockerfile site ondaire-site \
  --build-arg VER="$sha8" --build-arg SOURCE_DATE_EPOCH="$(git log -1 --format=%ct)"

step "stage the build: files, digests, manifest.json"
sh "$root/scripts/release/stage.sh" ondaire "$root/dist" \
  "harbor.rand0m.me/public/ondaire:$sha8" "harbor.rand0m.me/public/ondaire-site:$sha8"
