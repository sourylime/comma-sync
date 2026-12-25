#!/usr/bin/env bash
# Checks that the tools in DIR can do everything the app asks of them.
#   bash macos-app/check-ffmpeg.sh DIR
set -euo pipefail
D="$(cd "${1:?usage: check-ffmpeg.sh DIR}" && pwd)"
bad=0
miss() { echo "!! $*" >&2; bad=1; }

for t in ffmpeg ffprobe zstd; do
  [ -x "$D/$t" ] || { miss "$t is missing"; continue; }
  case "$(lipo -archs "$D/$t")" in *x86_64*arm64*|*arm64*x86_64*) ;; *) miss "$t isn't built for both Apple silicon and Intel" ;; esac
  out="$(otool -L "$D/$t" | awk '/^\t/ {print $1}' | grep -vE '^(/usr/lib/|/System/)' || true)"
  # No folder of the computer it was built on (GitHub's own build machine is fine).
  if strings -a "$D/$t" | grep -E '/Users/|/private/|/var/folders/' | grep -qvE '/Users/runner/'; then
    miss "$t contains a folder path of the computer it was built on"
  fi
  [ -z "$out" ] || miss "$t needs libraries that aren't part of macOS: $out"
done
[ $bad = 0 ] || exit 1

has() {   # KIND NAME...: listed by ffmpeg -KIND
  local kind="$1" list n; shift
  list="$("$D/ffmpeg" -hide_banner "-$kind")"
  for n in "$@"; do grep -qE "(^|[ ,])$n([ ,]|\$)" <<< "$list" || miss "no $n in $kind"; done
}
has encoders libx264 libx265 h264_videotoolbox hevc_videotoolbox aac pcm_s16le rawvideo png mjpeg
has decoders hevc h264 aac png
has demuxers hevc mpegts mov s16le lavfi concat
has muxers mp4 mpegts hevc s16le rawvideo null image2
has filters scale overlay pad crop format fps setpts select color aresample vstack hstack
has hwaccels videotoolbox
has protocols file pipe concat

# The Intel half too, where this Mac can run it (Rosetta).
if [ "$(uname -m)" = arm64 ]; then
  if arch -x86_64 /usr/bin/true 2>/dev/null; then
    arch -x86_64 "$D/ffmpeg" -v error -f lavfi -i testsrc2=s=320x200:r=20:d=1 -c:v libx264 -f null - || miss "the Intel half doesn't work"
  else
    echo "    (the Intel half was built but not run: no Rosetta here)"
  fi
fi

# And a real round trip: comma-style video and sound in, an mp4 of the right length out.
T="$(mktemp -d)"; trap 'rm -rf "$T"' EXIT
"$D/ffmpeg" -v error -f lavfi -i testsrc2=s=640x400:r=20:d=2 -c:v libx265 -preset ultrafast -x265-params bframes=0:log-level=none -f hevc "$T/a.hevc"
"$D/ffmpeg" -v error -f hevc -r 20 -i "$T/a.hevc" -f lavfi -i sine=d=2 -map 0:v -map 1:a -c:v copy -c:a aac -tag:v hvc1 -f mp4 "$T/a.mp4"
"$D/ffmpeg" -v error -i "$T/a.mp4" -vf scale=320:200 -c:v libx264 -c:a copy "$T/b.mp4"
len="$("$D/ffprobe" -v error -show_entries format=duration -of csv=p=0 "$T/b.mp4")"
awk -v l="$len" 'BEGIN { exit !(l > 1.9 && l < 2.2) }' || miss "a 2 second test video came out as ${len}s"
[ "$(echo hello | "$D/zstd" -q | "$D/zstd" -dq)" = hello ] || miss "zstd doesn't work"
[ $bad = 0 ] && echo "    all there"
exit $bad
