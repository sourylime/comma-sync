#!/usr/bin/env bash
#
# Build the ffmpeg, ffprobe and zstd that go inside a release of the macOS app, so nobody
# has to install Homebrew first. They are built from source, for Apple silicon and Intel,
# and link to nothing outside macOS (a Homebrew ffmpeg only runs where Homebrew is).
#
#   bash macos-app/build-ffmpeg.sh OUT_DIR [WORK_DIR]
#   FFMPEG_DIR=OUT_DIR bash macos-app/build.sh
#
# Needs Xcode's compiler, cmake, nasm and pkg-config (brew install cmake nasm pkgconf).
#
# OUT_DIR also gets licenses/ (build.sh puts it in the app) and sources/. ffmpeg with x264
# and x265 is under the GPL: whoever hands out the programs must offer their exact source
# too, so a release publishes sources/ next to the app.
set -euo pipefail

OUT="${1:?usage: build-ffmpeg.sh OUT_DIR [WORK_DIR]}"
WORK="${2:-$(mktemp -d)}"
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MIN_MACOS=14.0   # the same as build.sh
JOBS="${JOBS:-$(sysctl -n hw.ncpu)}"

# Pinned: a download that isn't exactly this file is refused.
FFMPEG=9.1
FFMPEG_SHA=1a4d394ae63d190a526cd052eb4415c156b5c5e2df37efab41a7de0b8fde2433
X265=4.4
X265_SHA=b33b181351b004994cc02a92b4d24f389c2d666caf5edb8a96a43422e0989aee
ZSTD=1.6.0
ZSTD_SHA=289bb207935e5b4f241239f9832e665fa6b9636c3f87f479e125371e13842b8e
X264_COMMIT=b35605ace3ddf7c1a5d67a2eb553f034aef41d55   # r3222; the commit id is the checksum

for t in cmake nasm pkg-config; do
  command -v "$t" >/dev/null || { echo "!! $t is missing (brew install cmake nasm pkgconf)" >&2; exit 1; }
done
mkdir -p "$OUT/licenses" "$OUT/sources" "$WORK/src"
OUT="$(cd "$OUT" && pwd)"; WORK="$(cd "$WORK" && pwd)"

fetch() {   # URL FILE SHA256
  local f="$OUT/sources/$2"
  [ -f "$f" ] || curl -fsSL --retry 3 -o "$f" "$1"
  echo "$3  $f" | shasum -a 256 -c - >/dev/null || { echo "!! $2 isn't the expected file" >&2; rm -f "$f"; exit 1; }
}
echo "==> Fetching the sources"
fetch "https://ffmpeg.org/releases/ffmpeg-$FFMPEG.tar.xz" "ffmpeg-$FFMPEG.tar.xz" "$FFMPEG_SHA"
fetch "https://github.com/Multicorewareinc/x265/releases/download/$X265/x265_$X265.tar.gz" "x265_$X265.tar.gz" "$X265_SHA"
fetch "https://github.com/meta/zstd/archive/refs/tags/v$ZSTD.tar.gz" "zstd-$ZSTD.tar.gz" "$ZSTD_SHA"
X264_TAR="$OUT/sources/x264-$X264_COMMIT.tar.gz"
if [ ! -f "$X264_TAR" ]; then
  rm -rf "$WORK/x264.git"
  git init -q --bare "$WORK/x264.git"
  git -C "$WORK/x264.git" fetch -q --depth 1 https://code.videolan.org/videolan/x264.git "$X264_COMMIT"
  git -C "$WORK/x264.git" archive --format=tar.gz --prefix="x264/" -o "$X264_TAR" "$X264_COMMIT"
fi
cp "${BASH_SOURCE[0]}" "$OUT/sources/"   # the build instructions are part of the source

rm -rf "${WORK:?}/src"; mkdir -p "$WORK/src"
for f in "ffmpeg-$FFMPEG.tar.xz" "x265_$X265.tar.gz" "zstd-$ZSTD.tar.gz" "x264-$X264_COMMIT.tar.gz"; do
  tar -xf "$OUT/sources/$f" -C "$WORK/src"
done
SRC="$WORK/src"

build_arch() {   # arm64 | x86_64
  local arch="$1" b="$WORK/$1" host
  local cc="clang -arch $arch -mmacosx-version-min=$MIN_MACOS"
  # The paths of the computer it was built on stay out of the programs.
  local flags="-O2 -ffile-prefix-map=$WORK=."
  [ "$arch" = arm64 ] && host=aarch64-apple-darwin || host=x86_64-apple-darwin
  rm -rf "$b"; mkdir -p "$b/x264" "$b/x265" "$b/ffmpeg" "$b/zstd" "$b/lib"

  echo "==> [$arch] x264"
  local as=(); [ "$arch" = x86_64 ] && as=(AS=nasm)
  ( cd "$b/x264" && env CC="$cc" "${as[@]+"${as[@]}"}" "$SRC/x264/configure" --host="$host" --prefix="$b/lib" \
      --enable-static --disable-cli --enable-pic --extra-cflags="$flags" --extra-asflags="$([ "$arch" = arm64 ] && echo "-arch arm64")" \
    && make -j"$JOBS" && make install ) > "$b/x264.log" 2>&1 || { tail -30 "$b/x264.log" >&2; return 1; }

  echo "==> [$arch] x265"
  ( cmake -S "$SRC/x265_$X265/source" -B "$b/x265" -DCMAKE_BUILD_TYPE=Release -DCMAKE_INSTALL_PREFIX="$b/lib" \
      -DCMAKE_SYSTEM_NAME=Darwin -DCMAKE_SYSTEM_PROCESSOR="$arch" -DCMAKE_OSX_ARCHITECTURES="$arch" \
      -DCMAKE_OSX_DEPLOYMENT_TARGET="$MIN_MACOS" -DCMAKE_C_FLAGS="$flags" -DCMAKE_CXX_FLAGS="$flags" \
      -DENABLE_SHARED=OFF -DENABLE_CLI=OFF \
    && cmake --build "$b/x265" -j "$JOBS" && cmake --install "$b/x265" ) > "$b/x265.log" 2>&1 ||
    { tail -30 "$b/x265.log" >&2; return 1; }

  echo "==> [$arch] ffmpeg"
  # --disable-autodetect: use only what is named here, never a library that happens to be
  # installed. ffmpeg stores this whole command line and shows it to anyone (ffmpeg
  # -buildconf), so no path of this computer may appear in it: a made-up prefix, and
  # configure is called by a relative path, which keeps full paths out of the code too.
  ( cd "$b/ffmpeg" && PKG_CONFIG_LIBDIR="$b/lib/lib/pkgconfig" "../../src/ffmpeg-$FFMPEG/configure" \
      --prefix=/usr/local --arch="$arch" --target-os=darwin --enable-cross-compile --cc="$cc" --cxx="clang++ -arch $arch -mmacosx-version-min=$MIN_MACOS" \
      --pkg-config=pkg-config --pkg-config-flags=--static \
      --disable-autodetect --disable-doc --disable-debug --disable-ffplay --disable-network --disable-shared --enable-static \
      --enable-gpl --enable-libx264 --enable-libx265 --enable-videotoolbox --enable-audiotoolbox --enable-zlib \
    && make -j"$JOBS" ffmpeg ffprobe ) > "$b/ffmpeg.log" 2>&1 || { tail -30 "$b/ffmpeg.log" >&2; return 1; }

  echo "==> [$arch] zstd"
  ( cp -R "$SRC/zstd-$ZSTD/." "$b/zstd" && make -C "$b/zstd/programs" -j"$JOBS" zstd CC="$cc" CFLAGS="$flags" \
      HAVE_ZLIB=0 HAVE_LZMA=0 HAVE_LZ4=0 ) > "$b/zstd.log" 2>&1 || { tail -30 "$b/zstd.log" >&2; return 1; }
}
build_arch arm64
build_arch x86_64

echo "==> Joining both architectures"
join() { lipo -create -output "$OUT/$1" "$WORK/arm64/$2" "$WORK/x86_64/$2"; strip -x "$OUT/$1"; codesign --force -s - "$OUT/$1" 2>/dev/null; }
join ffmpeg ffmpeg/ffmpeg
join ffprobe ffmpeg/ffprobe
join zstd zstd/programs/zstd

cp "$SRC/ffmpeg-$FFMPEG/COPYING.GPLv2" "$OUT/licenses/ffmpeg-GPLv2.txt"
cp "$SRC/ffmpeg-$FFMPEG/LICENSE.md" "$OUT/licenses/ffmpeg-LICENSE.md"
cp "$SRC/x264/COPYING" "$OUT/licenses/x264-GPLv2.txt"
cp "$SRC/x265_$X265/COPYING" "$OUT/licenses/x265-GPLv2.txt"
cp "$SRC/zstd-$ZSTD/LICENSE" "$OUT/licenses/zstd-BSD.txt"
cat > "$OUT/licenses/README.txt" <<TXT
Comma Sync runs these separate programs, which are included in the app:

  ffmpeg and ffprobe $FFMPEG, with x264 (${X264_COMMIT:0:8}) and x265 $X265   GNU GPL version 2 or later
  zstd $ZSTD                                                  BSD license

Their complete source code, and the script that built them, is
Comma-Sync-macOS-ffmpeg-source.tar on the same release page as this app:
https://github.com/sourylime/comma-sync/releases
TXT

echo "==> Checking what the app relies on"
bash "$HERE/check-ffmpeg.sh" "$OUT"
echo "==> Done: $OUT"
