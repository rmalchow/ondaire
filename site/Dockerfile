# Marketing-site image: build the static site, serve it with nginx.
# Build context is ./site:
#   docker build -t ondaire-site -f site/Dockerfile site
#   docker run --rm -p 8080:80 ondaire-site   →  http://localhost:8080
#
# Multi-arch friendly: the generator runs once on the BUILD platform (its output
# is byte-identical across arches) and only the nginx layer is per-arch — no
# emulation needed (the final stage has no RUN).

FROM --platform=$BUILDPLATFORM node:24-alpine AS build
ARG VER=
# Timestamp stamped onto every generated file (see the normalisation below).
# CI should pass the commit time so it is stable within a pipeline and moves
# between releases; the default keeps a bare `docker build` reproducible.
ARG SOURCE_DATE_EPOCH=1700000000
ENV ONDAIRE_VERSION=$VER
WORKDIR /site
COPY . .
# The CI job stages bin/ondaire-linux-* into src/assets/downloads/ and the ESP32
# images into src/assets/firmware/ before this build (see .gitlab-ci.yml
# docker-site); build.mjs hashes them into the download + flasher pages and they
# ship under /site/dist for direct download.
RUN node build.mjs            # → /site/dist (fully static)

# Split the heavy, independently-versioned payloads out of dist so each gets its
# OWN image layer below. Layer blobs are content-addressed, so a payload whose
# bytes did not change keeps its digest and is neither re-pushed nor re-pulled.
#
# It matters because dist is dominated by payloads, not by the site itself. With
# the full CI board matrix staged (10 boards x merged+app image):
#
#   downloads      18.0 MB   Go binaries, change per release
#   firmware       21.1 MB   ESP32 images, change per firmware build
#   img             7.1 MB   marketing images, change rarely
#   html/css/fonts  0.5 MB   the actual site, changes most often
#   -----------------------
#   dist           46.7 MB   previously ONE layer: any edit re-pushed all of it
#
# mkdir -p first: a local build with nothing staged has no downloads/firmware
# directory, and `mv` on a missing path would fail the build.
RUN mkdir -p dist/assets/downloads dist/assets/firmware dist/assets/img /payload \
 && mv dist/assets/downloads /payload/downloads \
 && mv dist/assets/firmware  /payload/firmware \
 && mv dist/assets/img       /payload/img

# Normalise mtimes on everything we ship. Without this the layers are NOT
# content-addressed in practice: re-running the generator restamps every file, so
# staging a different set of firmware images produced a byte-identical flash.html
# with a 3-second-newer mtime — and that alone changed the site layer's digest and
# re-pushed it. Pinning to SOURCE_DATE_EPOCH makes an unchanged payload keep its
# digest. It is per-commit rather than a fixed constant on purpose: nginx derives
# ETag from mtime+size, so a permanently frozen timestamp would let a same-sized
# edited file reuse a cached ETag and serve stale content.
RUN find /payload dist -exec touch -h -d "@${SOURCE_DATE_EPOCH}" {} +

FROM nginx:1.27-alpine
# Heaviest and least churny first, so an edit to the small site layer does not
# invalidate the BUILD cache for the payloads above it. (Push/pull dedupe is
# per-blob and order-independent; this ordering is for local rebuild speed.)
COPY --from=build /payload/downloads /usr/share/nginx/html/assets/downloads
COPY --from=build /payload/img       /usr/share/nginx/html/assets/img
COPY --from=build /payload/firmware  /usr/share/nginx/html/assets/firmware
# Everything else: HTML, CSS, JS, fonts. Small, and changes on any content edit.
# Merges into the directories above rather than replacing them.
#
# NOTE: build.mjs embeds each firmware image's SHA-256 and size into flash.html,
# so a firmware change also lands here — this layer cannot be fully decoupled from
# the firmware payload without moving that metadata into a JSON the page fetches
# at runtime. Keeping it small is what makes that coupling cheap: ~0.5 MB rides
# along instead of the 21 MB of .bin it describes.
COPY --from=build /site/dist         /usr/share/nginx/html
# nginx:alpine already serves /usr/share/nginx/html on :80 with a sane default.
EXPOSE 80
