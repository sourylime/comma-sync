#!/usr/bin/env bash
#
# Build the ffmpeg and ffprobe that go inside the Windows installers, the AppImage and the
# .rpm, so nobody has to install them first. The macOS app has its own script
# (macos-app/build-ffmpeg.sh); the same versions of the sources are used, read from there.
#
#   bash tools/build-ffmpeg.sh linux|windows OUT_DIR [WORK_DIR]
#
# Runs on Ubuntu; the Windows programs are cross-compiled. Needs:
#   sudo apt-get install -y build-essential cmake nasm pkg-config zlib1g-dev \
#        gcc-mingw-w64-x86-64-posix g++-mingw-w64-x86-64-posix libz-mingw-w64-dev   (Windows)
#
# OUT_DIR gets the two programs and licenses/ (both go in the app) and sources/. ffmpeg with
# x264 and x265 is under the GPL: whoever hands out the programs must offer their exact
# source too, so a release publishes sources/ next to the installers.
set -euo pipefail

TARGET="${1:?usage: build-ffmpeg.sh linux|windows OUT_DIR [WORK_DIR]}"
OUT="${2:?usage: build-ffmpeg.sh linux|windows OUT_DIR [WORK_DIR]}"
WORK="${3:-$(mktemp -d)}"
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
JOBS="${JOBS:-$(nproc)}"

# Pinned: a download that isn't exactly this file is refused.
eval "$(grep -E '^(FFMPEG|FFMPEG_SHA|X265|X265_SHA)=|^X264_COMMIT=' "$HERE/../macos-app/build-ffmpeg.sh" | sed 's/ *#.*//')"
# NVIDIA's encoder headers (MIT): NVENC is used when the computer's own driver offers it.
NVCODEC_COMMIT=1889e62e2d35ff7aa9baca2bceb14f053785e6f1   # n12.1.14.0; drivers 530 and later

case "$TARGET" in
  linux)   EXE="" ;;
  windows) EXE=".exe"; CROSS=x86_64-w64-mingw32 ;;
  *) echo "!! linux or windows, not $TARGET" >&2; exit 2 ;;
esac

for t in cmake nasm pkg-config make git curl; do
  command -v "$t" >/dev/null || { echo "!! $t is missing (see the top of this script)" >&2; exit 1; }
done
mkdir -p "$OUT/licenses" "$OUT/sources" "$WORK"
OUT="$(cd "$OUT" && pwd)"; WORK="$(cd "$WORK" && pwd)"

fetch() {   # URL FILE SHA256
  local f="$OUT/sources/$2"
  [ -f "$f" ] || curl -fsSL --retry 3 -o "$f" "$1"
  echo "$3  $f" | sha256sum -c - >/dev/null || { echo "!! $2 isn't the expected file" >&2; rm -f "$f"; exit 1; }
}
fetch_commit() {   # URL COMMIT NAME: the commit id is the checksum
  local tar="$OUT/sources/$3-$2.tar.gz"
  [ -f "$tar" ] && return
  rm -rf "$WORK/$3.git"
  git init -q --bare "$WORK/$3.git"
  git -C "$WORK/$3.git" fetch -q --depth 1 "$1" "$2"
  git -C "$WORK/$3.git" archive --format=tar.gz --prefix="$3/" -o "$tar" "$2"
}
echo "==> Fetching the sources"
fetch "https://ffmpeg.org/releases/ffmpeg-$FFMPEG.tar.xz" "ffmpeg-$FFMPEG.tar.xz" "$FFMPEG_SHA"
fetch "https://github.com/Multicorewareinc/x265/releases/download/$X265/x265_$X265.tar.gz" "x265_$X265.tar.gz" "$X265_SHA"
fetch_commit https://code.videolan.org/videolan/x264.git "$X264_COMMIT" x264
fetch_commit https://github.com/FFmpeg/nv-codec-headers.git "$NVCODEC_COMMIT" nv-codec-headers
cp "${BASH_SOURCE[0]}" "$OUT/sources/build-ffmpeg-windows-linux.sh"   # the build instructions are part of the source

SRC="$WORK/src"; B="$WORK/$TARGET"; LIB="$B/lib"
rm -rf "$SRC" "$B"; mkdir -p "$SRC" "$B/x265" "$B/x264" "$B/ffmpeg" "$LIB"
for f in "ffmpeg-$FFMPEG.tar.xz" "x265_$X265.tar.gz" "x264-$X264_COMMIT.tar.gz" "nv-codec-headers-$NVCODEC_COMMIT.tar.gz"; do
  tar -xf "$OUT/sources/$f" -C "$SRC"
done
# The paths of the computer it was built on stay out of the programs.
FLAGS="-O2 -ffile-prefix-map=$WORK=."

echo "==> [$TARGET] x264"
x264_args=(); [ "$TARGET" = windows ] && x264_args=(--host="$CROSS" --cross-prefix="$CROSS-")
( cd "$B/x264" && "$SRC/x264/configure" "${x264_args[@]+"${x264_args[@]}"}" --prefix="$LIB" \
    --enable-static --disable-cli --enable-pic --extra-cflags="$FLAGS" \
  && make -j"$JOBS" && make install ) > "$B/x264.log" 2>&1 || { tail -30 "$B/x264.log" >&2; exit 1; }

echo "==> [$TARGET] x265"
x265_args=()
if [ "$TARGET" = windows ]; then
  x265_args=(-DCMAKE_SYSTEM_NAME=Windows -DCMAKE_SYSTEM_PROCESSOR=AMD64
    -DCMAKE_C_COMPILER="$CROSS-gcc-posix" -DCMAKE_CXX_COMPILER="$CROSS-g++-posix"
    -DCMAKE_RC_COMPILER="$CROSS-windres" -DCMAKE_ASM_NASM_COMPILER=nasm)
fi
( cmake -S "$SRC/x265_$X265/source" -B "$B/x265" -DCMAKE_BUILD_TYPE=Release -DCMAKE_INSTALL_PREFIX="$LIB" \
    -DCMAKE_C_FLAGS="$FLAGS" -DCMAKE_CXX_FLAGS="$FLAGS" -DENABLE_SHARED=OFF -DENABLE_CLI=OFF -DENABLE_LIBNUMA=OFF \
    "${x265_args[@]+"${x265_args[@]}"}" \
  && cmake --build "$B/x265" -j "$JOBS" && cmake --install "$B/x265" ) > "$B/x265.log" 2>&1 ||
  { tail -30 "$B/x265.log" >&2; exit 1; }
# A static program can't use the shared GCC runtime that x265 asks for on Windows.
[ "$TARGET" = windows ] && sed -i 's/-lgcc_s/-lgcc_eh/g' "$LIB/lib/pkgconfig/x265.pc"

make -C "$SRC/nv-codec-headers" PREFIX="$LIB" install > "$B/nv-codec-headers.log" 2>&1

echo "==> [$TARGET] ffmpeg"
ff_args=()
if [ "$TARGET" = windows ]; then
  # Everything is linked in, so there is no DLL to ship or to miss.
  ff_args=(--arch=x86_64 --target-os=mingw32 --cross-prefix="$CROSS-" --cc="$CROSS-gcc-posix" --cxx="$CROSS-g++-posix"
    --extra-ldflags=-static --extra-libs="-lstdc++ -lpthread" --enable-w32threads --disable-pthreads)
fi
# --disable-autodetect: use only what is named here. ffmpeg stores this command line and
# shows it to anyone, so no path of this computer may appear in it.
( cd "$B/ffmpeg" && PKG_CONFIG_LIBDIR="$LIB/lib/pkgconfig" "../../src/ffmpeg-$FFMPEG/configure" \
    --prefix=/usr/local --pkg-config=pkg-config --pkg-config-flags=--static "${ff_args[@]+"${ff_args[@]}"}" \
    --disable-autodetect --disable-doc --disable-debug --disable-ffplay --disable-network --disable-shared --enable-static \
    --disable-indevs --enable-indev=lavfi --disable-outdevs \
    --enable-gpl --enable-libx264 --enable-libx265 --enable-zlib --enable-ffnvcodec --enable-nvenc --enable-nvdec --enable-cuvid \
  && make -j"$JOBS" "ffmpeg$EXE" "ffprobe$EXE" ) > "$B/ffmpeg.log" 2>&1 ||
  { tail -30 "$B/ffmpeg.log" >&2; [ -f "$B/ffmpeg/ffbuild/config.log" ] && tail -40 "$B/ffmpeg/ffbuild/config.log" >&2; exit 1; }

for t in ffmpeg ffprobe; do
  cp "$B/ffmpeg/$t$EXE" "$OUT/$t$EXE"
  if [ "$TARGET" = windows ]; then "$CROSS-strip" "$OUT/$t$EXE"; else strip "$OUT/$t"; fi
done

cp "$SRC/ffmpeg-$FFMPEG/COPYING.GPLv2" "$OUT/licenses/ffmpeg-GPLv2.txt"
cp "$SRC/ffmpeg-$FFMPEG/LICENSE.md" "$OUT/licenses/ffmpeg-LICENSE.md"
cp "$SRC/x264/COPYING" "$OUT/licenses/x264-GPLv2.txt"
cp "$SRC/x265_$X265/COPYING" "$OUT/licenses/x265-GPLv2.txt"
cat > "$OUT/licenses/README.txt" <<TXT
Comma Sync runs these separate programs, which are included in the app:

  ffmpeg and ffprobe $FFMPEG, with x264 (${X264_COMMIT:0:8}) and x265 $X265   GNU GPL version 2 or later
  built with NVIDIA's codec headers (MIT)

Their complete source code, and the script that built them, is
Comma-Sync-Linux-Windows-ffmpeg-source.tar on the same release page as this app:
https://github.com/sourylime/comma-sync/releases
TXT

echo "==> Checking what the app relies on"
bash "$HERE/check-ffmpeg.sh" "$TARGET" "$OUT"
echo "==> Done: $OUT"
