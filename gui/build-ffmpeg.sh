#!/usr/bin/env bash
#
# Build the ffmpeg and ffprobe that go inside the Windows installers, the AppImage and the .rpm, so
# nobody has to get them first. (The .deb has the system install them. The macOS app has its own
# script, macos-app/build-ffmpeg.sh, and the versions of the sources are read from there.)
#
#   bash gui/build-ffmpeg.sh linux|windows OUT_DIR [WORK_DIR]
#
# Runs on Ubuntu 24.04, as an older Linux can't run what a newer one makes. Windows is cross-compiled:
#   apt-get install -y build-essential cmake nasm pkg-config zlib1g-dev git curl xz-utils ca-certificates \
#     gcc-mingw-w64-x86-64-posix g++-mingw-w64-x86-64-posix libz-mingw-w64-dev
#
# OUT_DIR gets app/ (the programs and their licenses, for the installers) and sources/. ffmpeg with x264
# and x265 is under the GPL: whoever hands out the programs must offer their exact source too, so a
# release publishes sources/ next to the installers.
set -euo pipefail

usage="usage: build-ffmpeg.sh linux|windows OUT_DIR [WORK_DIR]"
TARGET="${1:?$usage}"; OUT="${2:?$usage}"
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PINS="$HERE/../macos-app/build-ffmpeg.sh"
JOBS="${JOBS:-$(nproc)}"

# Pinned: a download that isn't exactly this file is refused.
pin() { local v; v="$(sed -nE "s/^$1=([0-9a-f.]+)( .*)?\$/\1/p" "$PINS")"; [ -n "$v" ] || { echo "!! no $1 in $PINS" >&2; exit 1; }; echo "$v"; }
FFMPEG="$(pin FFMPEG)"; FFMPEG_SHA="$(pin FFMPEG_SHA)"; X265="$(pin X265)"; X265_SHA="$(pin X265_SHA)"; X264_COMMIT="$(pin X264_COMMIT)"
# NVIDIA's headers (MIT), to use a card's encoder when the computer has its driver. Not the newest: these
# also work with the drivers for older cards (470 and later; 12.1 asks for 530).
NVCODEC_COMMIT=43d91706e097565f57b311e567f0219838bcc2f6   # n11.1.5.3; the commit id is the checksum

case "$TARGET" in
  linux)   EXE=""; TOOL="" ;;
  windows) EXE=".exe"; TOOL=x86_64-w64-mingw32- ;;
  *) echo "$usage" >&2; exit 2 ;;
esac
for t in cmake nasm pkg-config make git curl "${TOOL}gcc"; do
  command -v "$t" >/dev/null || { echo "!! $t is missing (see the top of this script)" >&2; exit 1; }
done
mkdir -p "$OUT/app/licenses" "$OUT/sources" "${3:-${TMPDIR:-/tmp}}"
OUT="$(cd "$OUT" && pwd)"
WORK="$(mktemp -d "$(cd "${3:-${TMPDIR:-/tmp}}" && pwd)/ffmpeg-$TARGET.XXXXXX")"   # a new one each time

fetch() {   # URL FILE SHA256
  local f="$OUT/sources/$2"
  [ -f "$f" ] || { curl -fsSL --retry 3 -o "$WORK/$2" "$1" && mv "$WORK/$2" "$f"; }
  echo "$3  $f" | sha256sum -c - >/dev/null || { echo "!! $f isn't the expected file" >&2; exit 1; }
}
fetch_commit() {   # URL COMMIT NAME: git checks that what comes is this commit
  local tar="$OUT/sources/$3-$2.tar.gz"
  [ ! -f "$tar" ] || return 0
  git init -q --bare "$WORK/$3.git"
  git -C "$WORK/$3.git" fetch -q --depth 1 "$1" "$2"
  git -C "$WORK/$3.git" archive --format=tar.gz --prefix="$3/" -o "$WORK/$3.tar.gz" "$2" && mv "$WORK/$3.tar.gz" "$tar"
}
echo "==> Fetching the sources"
fetch "https://ffmpeg.org/releases/ffmpeg-$FFMPEG.tar.xz" "ffmpeg-$FFMPEG.tar.xz" "$FFMPEG_SHA"
fetch "https://github.com/Multicorewareinc/x265/releases/download/$X265/x265_$X265.tar.gz" "x265_$X265.tar.gz" "$X265_SHA"
fetch_commit https://code.videolan.org/videolan/x264.git "$X264_COMMIT" x264
fetch_commit https://github.com/FFmpeg/nv-codec-headers.git "$NVCODEC_COMMIT" nv-codec-headers
# The build instructions are part of the source.
cp "${BASH_SOURCE[0]}" "$OUT/sources/build-ffmpeg-linux-windows.sh"; cp "$PINS" "$OUT/sources/build-ffmpeg-macos.sh"

SRC="$WORK/src"; B="$WORK/build"; LIB="$B/lib"
mkdir -p "$SRC" "$B"/{x264,x265,ffmpeg,ffprobe} "$LIB"
for f in "ffmpeg-$FFMPEG.tar.xz" "x265_$X265.tar.gz" "x264-$X264_COMMIT.tar.gz" "nv-codec-headers-$NVCODEC_COMMIT.tar.gz"; do
  tar -xf "$OUT/sources/$f" -C "$SRC"
done
# The paths of the computer it was built on stay out of the programs.
FLAGS="-O2 -ffile-prefix-map=$WORK=."

step() {   # NAME: runs build_NAME. What it says only matters when it fails
  local log="$B/$1.log"; echo "==> [$TARGET] $1"
  ( "build_$1" ) > "$log" 2>&1 || { tail -30 "$log" >&2; [ ! -f "$B/$1/ffbuild/config.log" ] || tail -30 "$B/$1/ffbuild/config.log" >&2; exit 1; }
}
build_x264() {
  local args=(); [ -z "$TOOL" ] || args=(--host=x86_64-w64-mingw32 --cross-prefix="$TOOL")
  cd "$B/x264" && "$SRC/x264/configure" "${args[@]}" --prefix="$LIB" --enable-static --disable-cli --enable-pic --bit-depth=8 --extra-cflags="$FLAGS" &&
    make -j"$JOBS" && make install
}
build_x265() {
  local args=()
  [ -z "$TOOL" ] || args=(-DCMAKE_SYSTEM_NAME=Windows -DCMAKE_SYSTEM_PROCESSOR=AMD64 -DCMAKE_C_COMPILER="${TOOL}gcc-posix"
    -DCMAKE_CXX_COMPILER="${TOOL}g++-posix" -DCMAKE_RC_COMPILER="${TOOL}windres" -DCMAKE_ASM_NASM_COMPILER=nasm)
  cmake -S "$SRC/x265_$X265/source" -B "$B/x265" -DCMAKE_BUILD_TYPE=Release -DCMAKE_INSTALL_PREFIX="$LIB" -DCMAKE_C_FLAGS="$FLAGS" \
    -DCMAKE_CXX_FLAGS="$FLAGS" -DENABLE_SHARED=OFF -DENABLE_CLI=OFF -DENABLE_LIBNUMA=OFF -DENABLE_PIC=ON "${args[@]}" &&
    cmake --build "$B/x265" -j "$JOBS" && cmake --install "$B/x265" &&
    # The C++ runtime goes in, so that no version of it has to be there.
    sed -i 's/-lstdc++/-l:libstdc++.a/g; s/-lgcc_s/-lgcc_eh/g' "$LIB/lib/pkgconfig/x265.pc"
}
build_headers() { make -C "$SRC/nv-codec-headers" PREFIX="$LIB" install; }

# Only what the engine uses goes in, with a little to spare (the last line of the filters, and what its tests
# ask for). That makes the programs a fraction of their usual size, and leaves out hundreds of readers for
# formats nobody has here. check-ffmpeg.sh and the engine's tests notice when something is missing.
# --disable-autodetect: never a library that happens to be installed. ffmpeg stores this command line and
# shows it to anyone, so no path of this computer may appear in it: a made-up prefix, and configure is
# called by a relative path.
COMMON=(--prefix=/usr/local --pkg-config=pkg-config --pkg-config-flags=--static --disable-everything --disable-autodetect
  --disable-doc --disable-debug --disable-programs --disable-network --disable-shared --enable-static --enable-gpl --enable-zlib
  --enable-decoder=hevc,h264,aac,mjpeg,png,rawvideo,pcm_s16le,wrapped_avframe,mpeg4
  --enable-parser=hevc,h264,aac,mjpeg,png,mpeg4video
  --enable-demuxer=hevc,h264,mov,mpegts,aac,pcm_s16le,rawvideo,concat,matroska,hls,image2,image2pipe,image_png_pipe,image_jpeg_pipe
  --enable-bsf=setts,hevc_mp4toannexb,h264_mp4toannexb,aac_adtstoasc,extract_extradata,hevc_metadata,h264_metadata,null
  --enable-protocol=file,pipe,concat,data)
if [ -n "$TOOL" ]; then
  # Everything is linked in, so there is no DLL to ship or to miss.
  COMMON+=(--arch=x86_64 --target-os=mingw32 --cross-prefix="$TOOL" --cc="${TOOL}gcc-posix" --cxx="${TOOL}g++-posix"
    --extra-ldflags=-static --enable-w32threads --disable-pthreads)
else
  COMMON+=(--extra-ldflags=-static-libgcc)
fi
make_one() {   # ffmpeg|ffprobe OPTION...
  local name="$1"; shift
  cd "$B/$name" && PKG_CONFIG_LIBDIR="$LIB/lib/pkgconfig" "../../src/ffmpeg-$FFMPEG/configure" "${COMMON[@]}" "--enable-$name" "$@" &&
    make -j"$JOBS" "$name$EXE"
}
build_ffmpeg() {
  make_one ffmpeg --enable-libx264 --enable-libx265 --enable-ffnvcodec --enable-nvenc --enable-nvdec --enable-indev=lavfi \
    --enable-hwaccel=hevc_nvdec,h264_nvdec \
    --enable-encoder=libx264,libx265,h264_nvenc,hevc_nvenc,aac,mjpeg,png,rawvideo,pcm_s16le,wrapped_avframe,mpeg4 \
    --enable-muxer=mp4,mov,mpegts,hevc,h264,hls,adts,pcm_s16le,rawvideo,null,image2,image2pipe,mjpeg,matroska,md5,framemd5 \
    --enable-filter=alphamerge,aresample,color,crop,format,fps,hstack,hwupload,overlay,pad,scale,select,setpts,setsar,split,testsrc,testsrc2,vstack \
    --enable-filter=null,anull,copy,acopy,aformat,trim,atrim,asetpts,setdar,concat,asplit,sine,mandelbrot,scroll,loop,adelay \
    --enable-filter=nullsrc,anullsrc,tpad,apad,volume,amix,transpose,blend,gblur,geq,eq,tile,thumbnail,drawbox,fade,afade,showinfo,metadata
}
# It only looks at files, so it goes without what makes and changes them.
build_ffprobe() { make_one ffprobe --disable-avfilter --disable-avdevice --disable-swscale; }

for s in x264 x265 headers ffmpeg ffprobe; do step $s; done
for t in ffmpeg ffprobe; do cp "$B/$t/$t$EXE" "$OUT/app/"; "${TOOL}strip" "$OUT/app/$t$EXE"; done

L="$OUT/app/licenses"
cp "$SRC/ffmpeg-$FFMPEG/COPYING.GPLv2" "$L/ffmpeg-GPLv2.txt"; cp "$SRC/ffmpeg-$FFMPEG/LICENSE.md" "$L/ffmpeg-LICENSE.md"
cp "$SRC/x264/COPYING" "$L/x264-GPLv2.txt"; cp "$SRC/x265_$X265/COPYING" "$L/x265-GPLv2.txt"
sed '/\*\//q' "$SRC/nv-codec-headers/include/ffnvcodec/nvEncodeAPI.h" > "$L/nv-codec-headers-MIT.txt"
cat > "$L/README.txt" <<TXT
Comma Sync runs these separate programs, which are included in the app:

  ffmpeg and ffprobe $FFMPEG, with x264 (${X264_COMMIT:0:8}) and x265 $X265   GNU GPL version 2 or later
  built with NVIDIA's codec headers (MIT)

Their complete source code, and the script that built them, is
Comma-Sync-Linux-Windows-ffmpeg-source.tar on the same release page as this app:
https://github.com/sourylime/comma-sync/releases
TXT

echo "==> Checking what the app relies on"
bash "$HERE/check-ffmpeg.sh" "$TARGET" "$OUT/app"
echo "==> Done: $OUT"; ls -la "$OUT/app"
