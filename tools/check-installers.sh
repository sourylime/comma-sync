#!/usr/bin/env bash
# Looks inside the built Linux and Windows installers for the bundled ffmpeg.
#   bash tools/check-installers.sh gui/src-tauri/target/release/bundle
set -euo pipefail
B="$(cd "${1:?usage: check-installers.sh BUNDLE_DIR}" && pwd)"
tmp="$(mktemp -d)"

if [ "${RUNNER_OS:-$(uname -s)}" = Windows ]; then
  has_both() {   # LISTING
    grep -qi 'ffmpeg\.exe' <<< "$1" && grep -qi 'ffprobe\.exe' <<< "$1" ||
      { echo "!! ffmpeg.exe or ffprobe.exe isn't in it" >&2; echo "$1" >&2; return 1; }
  }
  for f in "$B"/nsis/*-setup.exe; do
    echo "==> $(basename "$f")"
    has_both "$(7z l "$f")"
  done
  for f in "$B"/msi/*.msi; do   # its file list is only readable once it is unpacked
    echo "==> $(basename "$f")"
    MSYS_NO_PATHCONV=1 msiexec /a "$(cygpath -w "$f")" /qn TARGETDIR="$(cygpath -w "$tmp/msi")"
    has_both "$(find "$tmp/msi" -name '*.exe')"
  done
  exit 0
fi

run_all() {   # DIR of an unpacked installer
  local t p
  for t in ffmpeg ffprobe; do
    p="$(find "$1" -type f -path "*/ffmpeg/$t" | head -1)"
    [ -n "$p" ] || { echo "!! no $t in it" >&2; return 1; }
    [ -x "$p" ] || { echo "!! $t isn't executable" >&2; return 1; }
    "$p" -hide_banner -version | head -1
  done
}
# bsdtar reads an .rpm as it is.
command -v bsdtar >/dev/null || { sudo apt-get update >/dev/null && sudo apt-get install -y libarchive-tools >/dev/null; }
for f in "$B"/appimage/*.AppImage; do
  echo "==> $(basename "$f")"
  chmod +x "$f"; mkdir "$tmp/appimage"; (cd "$tmp/appimage" && "$f" --appimage-extract >/dev/null)
  run_all "$tmp/appimage"
done
for f in "$B"/rpm/*.rpm; do
  echo "==> $(basename "$f")"
  mkdir "$tmp/rpm"; bsdtar -xf "$f" -C "$tmp/rpm"
  run_all "$tmp/rpm"
done
