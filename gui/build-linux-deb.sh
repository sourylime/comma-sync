#!/usr/bin/env bash
# Build the Linux .deb locally. Nothing is pushed and nothing is published — the
# whole thing runs in a throwaway amd64 Debian container on this machine.
#
# The container matches the target (Debian 13 trixie), so the generated package
# depends on the library names trixie actually ships (libwebkit2gtk-4.1-0,
# libgtk-3-0). Building on a different release produces a .deb that will not
# install there.
#
#   ./build-linux-deb.sh            build
#   DEPLOY=test@host ./build-linux-deb.sh    build, then scp it to that host
set -euo pipefail

REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BUILD="${BUILD_DIR:-/tmp/comma-sync-linux-build}"
IMAGE=commasync-linux-build
TRIPLE=x86_64-unknown-linux-gnu

echo "==> repo:  $REPO"
echo "==> build: $BUILD"

# 1. Toolchain image (cached after the first run; ~10 min the first time).
if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
  echo "==> building the $IMAGE toolchain image (first run only)"
  mkdir -p "$BUILD"
  cat > "$BUILD/Dockerfile" <<'DOCKER'
FROM --platform=linux/amd64 debian:trixie
RUN apt-get update && apt-get install -y --no-install-recommends \
      build-essential curl wget file pkg-config ca-certificates git \
      libwebkit2gtk-4.1-dev libgtk-3-dev librsvg2-dev patchelf \
      libayatana-appindicator3-dev libssl-dev libsoup-3.0-dev \
      dpkg-dev fakeroot \
 && rm -rf /var/lib/apt/lists/*
RUN curl --proto '=https' --tlsv1.2 -sSf https://sh.rustup.rs \
      | sh -s -- -y --default-toolchain stable --profile minimal
ENV PATH=/root/.cargo/bin:$PATH
RUN cargo install tauri-cli --version "^2.0" --locked
WORKDIR /src
DOCKER
  docker build --platform linux/amd64 -t "$IMAGE" "$BUILD"
fi

# 2. Cross-compile the Go core as the Tauri sidecar. Go cross-compiles natively,
#    so this runs at full speed on the host rather than under emulation.
echo "==> building the Go core for linux/amd64"
mkdir -p "$BUILD/gui/src-tauri/binaries"
( cd "$REPO/core" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags "-s -w" \
    -o "$BUILD/gui/src-tauri/binaries/comma-sync-$TRIPLE" . )

# 3. Stage the GUI. target/ is deliberately preserved between runs (it is the
#    Rust build cache — excluding it would mean a full rebuild every time), and
#    the macOS sidecar is dropped so the bundler does not look for it.
echo "==> staging the GUI sources"
rsync -a --exclude 'src-tauri/target' --exclude '.DS_Store' \
      --exclude 'src-tauri/binaries' "$REPO/gui/" "$BUILD/gui/"
rm -f "$BUILD"/gui/src-tauri/binaries/*apple-darwin

# 4. Bundle. BETA=1 builds the side-by-side "Comma Sync Beta" instead, which is
#    meant to be unpacked and run in place rather than installed — so it cannot
#    collide with the working install over /usr/bin/comma-sync.
CONF=""
NAME="Comma Sync"
if [ -n "${BETA:-}" ]; then
  CONF="--config tauri.beta.conf.json"
  NAME="Comma Sync Beta"
fi
echo "==> building the .deb ($NAME)"
docker run --rm --platform linux/amd64 -v "$BUILD/gui:/src" "$IMAGE" \
  bash -lc "cd /src/src-tauri && cargo tauri build --bundles deb $CONF"

DEB="$(find "$BUILD/gui/src-tauri/target/release/bundle/deb" -name '*.deb' -newermt '-5 minutes' | head -1)"
[ -n "$DEB" ] || DEB="$(find "$BUILD/gui/src-tauri/target/release/bundle/deb" -name '*.deb' | head -1)"
echo
echo "==> built: $DEB"
sha256sum "$DEB" 2>/dev/null || shasum -a 256 "$DEB"

if [ -n "${DEPLOY:-}" ] && [ -n "${BETA:-}" ]; then
  # Unpacked in place, never installed: no sudo, no /usr/bin file conflict with
  # the stable package, and the stable app keeps working untouched.
  echo "==> deploying the beta to $DEPLOY:~/comma-sync-beta/"
  scp -q "$DEB" "$DEPLOY:/tmp/comma-sync-beta.deb"
  scp -q "$REPO/gui/setup-beta-remote.sh" "$DEPLOY:/tmp/setup-beta-remote.sh"
  ssh "$DEPLOY" 'sh /tmp/setup-beta-remote.sh && rm -f /tmp/setup-beta-remote.sh'
  echo "==> run it with:  ~/comma-sync-beta/run-beta.sh  (or \"Comma Sync Beta\" in the menu)"
elif [ -n "${DEPLOY:-}" ]; then
  echo "==> copying to $DEPLOY:~/cstest/comma-sync-fixed.deb"
  ssh "$DEPLOY" 'mkdir -p ~/cstest'
  scp -q "$DEB" "$DEPLOY:~/cstest/comma-sync-fixed.deb"
  echo "==> install it there with:  sudo dpkg -i ~/cstest/comma-sync-fixed.deb"
fi
