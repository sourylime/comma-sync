#!/usr/bin/env bash
# Opens the built installers and checks the ffmpeg inside, on the system they are for: it's in all of them
# but the .deb, which has the system install one.
#   bash gui/check-installers.sh gui/src-tauri/target/release/bundle
set -euo pipefail
B="$(cd "${1:?usage: check-installers.sh BUNDLE_DIR}" && pwd)"
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
T="$(mktemp -d)"; n=0
look() {   # SYSTEM NAME: in the folder $T/NAME
  local f; f="$(find "$T/$2" -type f -path '*/ffmpeg/*' \( -name ffprobe -o -name ffprobe.exe \) | head -1)"
  [ -n "$f" ] || { echo "!! no ffmpeg in the $2" >&2; exit 1; }
  [ -f "$(dirname "$f")/licenses/README.txt" ] || { echo "!! no licenses in the $2" >&2; exit 1; }
  echo "==> $2"; bash "$HERE/check-ffmpeg.sh" "$1" "$(dirname "$f")"; n=$((n + 1))
}
shopt -s nullglob
case "$(uname -s)" in
Linux)
  for f in "$B"/appimage/*.AppImage; do chmod +x "$f"; mkdir -p "$T/appimage"; (cd "$T/appimage" && "$f" --appimage-extract >/dev/null); look linux appimage; done
  for f in "$B"/rpm/*.rpm; do
    command -v bsdtar >/dev/null || sudo apt-get install -y libarchive-tools >/dev/null
    mkdir -p "$T/rpm"; bsdtar -xf "$f" -C "$T/rpm"; look linux rpm; done
  for f in "$B"/deb/*.deb; do list="$(dpkg-deb -c "$f")"; case "$list" in */ffmpeg*) echo "!! there is an ffmpeg in the .deb" >&2; exit 1 ;; esac; done ;;
MINGW*|MSYS*)
  for f in "$B"/nsis/*-setup.exe; do 7z x -y -o"$(cygpath -w "$T/setup")" "$(cygpath -w "$f")" >/dev/null; look windows setup; done
  for f in "$B"/msi/*.msi; do MSYS_NO_PATHCONV=1 msiexec /a "$(cygpath -w "$f")" /qn TARGETDIR="$(cygpath -w "$T/msi")"; look windows msi; done ;;
*) echo "!! run this on Linux or Windows" >&2; exit 1 ;;
esac
[ $n = 2 ] || { echo "!! $n installers with ffmpeg, not 2" >&2; exit 1; }
