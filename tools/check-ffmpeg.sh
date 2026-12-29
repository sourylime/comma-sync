#!/usr/bin/env bash
# Checks that the Windows or Linux tools in DIR need nothing that a computer may not have,
# and, where they can be run here, that they can do what the app asks of them.
#   bash tools/check-ffmpeg.sh linux|windows DIR
set -euo pipefail
TARGET="${1:?usage: check-ffmpeg.sh linux|windows DIR}"
D="$(cd "${2:?usage: check-ffmpeg.sh linux|windows DIR}" && pwd)"
bad=0
miss() { echo "!! $*" >&2; bad=1; }

if [ "$TARGET" = windows ]; then
  for t in ffmpeg.exe ffprobe.exe; do
    [ -f "$D/$t" ] || { miss "$t is missing"; continue; }
    # Only DLLs that are part of Windows. (The GCC, winpthread and zlib ones are not.)
    out="$(x86_64-w64-mingw32-objdump -p "$D/$t" | awk '/DLL Name:/ {print tolower($3)}' |
      grep -vE '^(api-ms-win-.*|advapi32|bcrypt|gdi32|kernel32|msvcrt|ole32|oleaut32|psapi|shell32|shlwapi|user32|ws2_32)\.dll$' || true)"
    [ -z "$out" ] || miss "$t needs DLLs that aren't part of Windows: $out"
  done
  [ $bad = 0 ] || exit 1
  exit 0   # they are run by the Windows job
fi

for t in ffmpeg ffprobe; do
  [ -x "$D/$t" ] || { miss "$t is missing"; continue; }
  # Only libraries every desktop Linux has.
  out="$(ldd "$D/$t" | awk '{print $1}' | grep -vE '^(linux-vdso|/lib64/ld-linux|lib(c|m|mvec|dl|rt|pthread|stdc\+\+|gcc_s|z)\.so)' || true)"
  [ -z "$out" ] || miss "$t needs libraries a computer may not have: $out"
done
[ $bad = 0 ] || exit 1

has() {   # KIND NAME...: listed by ffmpeg -KIND
  local kind="$1" list n; shift
  list="$("$D/ffmpeg" -hide_banner "-$kind")"
  for n in "$@"; do grep -qE "(^|[ ,])$n([ ,]|\$)" <<< "$list" || miss "no $n in $kind"; done
}
has encoders libx264 libx265 h264_nvenc hevc_nvenc aac pcm_s16le rawvideo png mjpeg
has decoders hevc h264 aac png
has demuxers hevc mpegts mov s16le lavfi concat
has muxers mp4 mpegts hevc s16le rawvideo null image2
has filters scale overlay pad crop format fps setpts select color aresample vstack hstack
has hwaccels cuda
has protocols file pipe concat
exit $bad
