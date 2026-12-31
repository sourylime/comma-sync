#!/usr/bin/env bash
# Checks that the ffmpeg and ffprobe in DIR (gui/build-ffmpeg.sh) need nothing a computer may not have, and,
# where they can be run here, that they can do what the app asks of them. The engine's own tests, run with
# them, check the rest.
#   bash gui/check-ffmpeg.sh linux|windows DIR
set -euo pipefail
usage="usage: check-ffmpeg.sh linux|windows DIR"
TARGET="${1:?$usage}"; D="$(cd "${2:?$usage}" && pwd)"
bad=0; miss() { echo "!! $*" >&2; bad=1; }
[ "$TARGET" = windows ] && EXE=.exe || EXE=""
case "$(uname -s)" in MINGW*|MSYS*|CYGWIN*) here=windows ;; Linux) here=linux ;; *) here=other ;; esac

for t in ffmpeg ffprobe; do
  f="$D/$t$EXE"; [ -f "$f" ] || { miss "$t is missing"; continue; }
  # No folder of the computer it was built on.
  ! grep -aqE '/(home|root|tmp|github|__w)/[A-Za-z0-9._-]+/' "$f" || miss "$t contains a folder path of the computer it was built on"
  if [ "$TARGET" = linux ]; then
    need="$(objdump -p "$f" | awk '/NEEDED/ {print $2}' | grep -vE '^(ld-linux-x86-64|lib(c|m|mvec|dl|rt|pthread|z))\.so' || true)"
  elif command -v x86_64-w64-mingw32-objdump >/dev/null; then   # only DLLs that are part of Windows
    need="$(x86_64-w64-mingw32-objdump -p "$f" | awk '/DLL Name:/ {print tolower($3)}' |
      grep -vE '^(api-ms-win-.*|advapi32|bcrypt|gdi32|kernel32|msvcrt|ole32|oleaut32|psapi|shell32|shlwapi|user32|ws2_32)\.dll$' || true)"
  else need=""; fi
  [ -z "$need" ] || miss "$t needs libraries a computer may not have: $need"
done
[ $bad = 0 ] || exit 1
[ "$here" = "$TARGET" ] || { echo "    nothing missing (not run: this isn't $TARGET)"; exit 0; }

has() {   # KIND NAME...: listed by ffmpeg -KIND
  local kind="$1" list n; shift
  list="$("$D/ffmpeg$EXE" -hide_banner "-$kind" | tr -d '\r')"
  for n in "$@"; do grep -qE "(^|[ ,])$n([ ,]|\$)" <<< "$list" || miss "no $n in $kind"; done
}
has encoders libx264 libx265 h264_nvenc hevc_nvenc aac pcm_s16le rawvideo png mjpeg
has decoders hevc h264 aac png mjpeg
has demuxers hevc mpegts mov s16le lavfi concat
has muxers mp4 mpegts hevc hls s16le rawvideo null image2
has filters scale overlay pad crop format fps setpts setsar select color aresample vstack hstack alphamerge split hwupload testsrc testsrc2
has bsfs setts hevc_mp4toannexb h264_mp4toannexb aac_adtstoasc
has hwaccels cuda
has protocols file pipe concat

# A round trip: comma-style video and sound in, an mp4 of the right length out, and a still of it.
T="$(mktemp -d)"; ff() { "$D/ffmpeg$EXE" -v error -nostdin -y "$@"; }; cd "$T"
ff -f lavfi -i testsrc2=s=640x400:r=20:d=2 -c:v libx265 -preset ultrafast -x265-params bframes=0:log-level=none -f hevc a.hevc
ff -f hevc -r 20 -i a.hevc -f lavfi -i sine=d=2 -map 0:v -map 1:a -c:v copy -c:a aac -tag:v hvc1 -f mp4 a.mp4
ff -i a.mp4 -vf scale=320:200 -c:v libx264 -c:a copy b.mp4
ff -i b.mp4 -frames:v 1 c.jpg; [ -s c.jpg ] || miss "no still"
len="$("$D/ffprobe$EXE" -v error -show_entries format=duration -of csv=p=0 b.mp4 | tr -d '\r')"
awk -v l="$len" 'BEGIN { exit !(l > 1.9 && l < 2.2) }' || miss "a 2 second test video came out as ${len}s"
rm -f a.hevc a.mp4 b.mp4 c.jpg; cd /; rmdir "$T"
[ $bad = 0 ] && echo "    all there"
exit $bad
