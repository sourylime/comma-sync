#!/usr/bin/env bash
#
# Build "Comma Sync.app" — the SwiftUI macOS UI wired to the bundled Go core.
# This is THE macOS build of Comma Sync. (The legacy comma-sync.sh engine is retired
# but kept in the repo for anyone who still wants it.) Requires macOS + Xcode CLT + Go.
#
set -euo pipefail

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$DIR/.." && pwd)"
CORE="$ROOT/core"
# APP_NAME lets a test build install alongside the real app (e.g. "Comma Sync Beta").
APP_NAME="${APP_NAME:-Comma Sync}"
# The beta MUST NOT share the release's bundle identifier. macOS ties an app's privacy
# permissions to its identifier plus its signature, so two apps claiming one identifier
# invalidate each other's grants every time either is rebuilt — which silently strips the
# release app of local network and disk access. A name with "Beta" in it therefore gets
# the .beta identifier unless BUNDLE_ID says otherwise (settings don't carry over between
# the two; copy them with `defaults` if wanted).
# com.example.* is placeholder namespace that should never have shipped, and macOS has
# already recorded a permission denial against it on machines that ran the broken builds.
# A denial sticks to the identifier, so those installs can never prompt again. A real
# identifier gives every install a clean slate.
case "$APP_NAME" in
  *[Bb]eta*) DEFAULT_ID="com.sourylime.commasync.beta" ;;
  *)         DEFAULT_ID="com.sourylime.commasync" ;;
esac
BUNDLE_ID="${BUNDLE_ID:-$DEFAULT_ID}"
APP="$ROOT/${APP_NAME}.app"
# The version follows the core's (core/update.go), with -beta on a beta build.
CORE_VERSION="$(sed -nE 's/^const coreVersion = "([^"]+)".*/\1/p' "$CORE/update.go")"
case "$APP_NAME" in
  *[Bb]eta*) APP_VERSION="${APP_VERSION:-${CORE_VERSION}-beta}" ;;
  *)         APP_VERSION="${APP_VERSION:-$CORE_VERSION}" ;;
esac
# The oldest macOS the app runs on. The UI uses macOS 14 SwiftUI (two-value onChange,
# SettingsLink, dismissWindow), so it can't go lower without code changes.
MIN_MACOS=14.0

echo "==> Building universal Go core (arm64 + x86_64)"
# Both at once, here and below. Each is waited for by itself: a plain "wait" hides a failure.
( cd "$CORE"
  GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o "$DIR/core-arm64" . & one=$!
  GOOS=darwin GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o "$DIR/core-amd64" . & two=$!
  wait "$one"; wait "$two" )
lipo -create -output "$DIR/comma-sync" "$DIR/core-arm64" "$DIR/core-amd64"
rm -f "$DIR/core-arm64" "$DIR/core-amd64"

echo "==> Compiling the app (arm64 + x86_64, macOS $MIN_MACOS and later)"
# Every Swift file in this folder is part of the app. Both architectures are built, so the
# app runs natively on Intel Macs too (the core already is universal).
SWIFT_SRC=("$DIR"/*.swift)
FRAMEWORKS=(-framework SwiftUI -framework AppKit -framework IOKit -framework UserNotifications
            -framework ServiceManagement -framework Network -framework WebKit)
compile() {
  swiftc -parse-as-library -O -target "$1-apple-macos$MIN_MACOS" "${SWIFT_SRC[@]}" \
    -o "$DIR/CommaSync-$1" "${FRAMEWORKS[@]}"
}
compile arm64 & one=$!
compile x86_64 & two=$!
wait "$one"; wait "$two"
lipo -create -output "$DIR/CommaSync" "$DIR/CommaSync-arm64" "$DIR/CommaSync-x86_64"
rm -f "$DIR/CommaSync-arm64" "$DIR/CommaSync-x86_64"

echo "==> Building app icon"
# The beta's icon says so, to tell the two apart in the Dock.
case "$APP_NAME" in
  *[Bb]eta*) ICON="$DIR/icon_beta.png" ;;
  *)         ICON="$DIR/icon_1024.png" ;;
esac
ICONS="$(mktemp -d)"; mkdir "$ICONS/icon.iconset"
for sz in 16 32 128 256 512; do
  sips -z $sz $sz "$ICON" --out "$ICONS/icon.iconset/icon_${sz}x${sz}.png" >/dev/null
  d=$((sz*2)); sips -z $d $d "$ICON" --out "$ICONS/icon.iconset/icon_${sz}x${sz}@2x.png" >/dev/null
done
iconutil -c icns "$ICONS/icon.iconset" -o "$ICONS/icon.icns"

echo "==> Assembling $APP"
rm -rf "$APP"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
mv "$DIR/CommaSync" "$APP/Contents/MacOS/CommaSync"
# The core goes in MacOS/, not Resources/. Executables under Resources/ are signed as
# plain resources, so macOS does not treat them as part of the app. The core is what
# opens the network connections and reads the footage volume, and as an unrecognised
# executable its requests are denied WITHOUT a prompt — the app then never shows up in
# System Settings under Local Network or Files and Folders, with no way to grant it.
mv "$DIR/comma-sync" "$APP/Contents/MacOS/comma-sync"
chmod +x "$APP/Contents/MacOS/comma-sync"
mv "$ICONS/icon.icns" "$APP/Contents/Resources/icon.icns"; rm -rf "$ICONS"

# Optional: bundle ffmpeg and ffprobe so the app works without
# Homebrew. FFMPEG_DIR names a folder holding STATIC builds of them; the app looks in its
# own MacOS folder before anywhere else. A build that links to anything outside the system
# libraries (a Homebrew one does) would break on another Mac, so it's refused.
# build-ffmpeg.sh makes such a folder.
BUNDLED_TOOLS=()
if [ -n "${FFMPEG_DIR:-}" ]; then
  echo "==> Bundling tools from $FFMPEG_DIR"
  for tool in ffmpeg ffprobe; do
    src="$FFMPEG_DIR/$tool"
    [ -x "$src" ] || { echo "!! $src is missing" >&2; exit 1; }
    # Library lines are tab-indented (a universal binary adds a header per architecture).
    outside="$(otool -L "$src" | awk '/^\t/ {print $1}' | grep -vE '^(/usr/lib/|/System/)' || true)"
    if [ -n "$outside" ]; then
      echo "!! $src links to libraries outside the system — use a static build:" >&2
      echo "$outside" >&2
      exit 1
    fi
    cp "$src" "$APP/Contents/MacOS/$tool"
    chmod +x "$APP/Contents/MacOS/$tool"
    BUNDLED_TOOLS+=("$APP/Contents/MacOS/$tool")
  done
  [ ! -d "$FFMPEG_DIR/licenses" ] || cp -R "$FFMPEG_DIR/licenses" "$APP/Contents/Resources/Licenses"
fi

cat > "$APP/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleName</key><string>${APP_NAME}</string>
  <key>CFBundleDisplayName</key><string>${APP_NAME}</string>
  <key>CFBundleExecutable</key><string>CommaSync</string>
  <key>CFBundleIconFile</key><string>icon</string>
  <key>CFBundleIdentifier</key><string>${BUNDLE_ID}</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>${APP_VERSION}</string>
  <key>CFBundleVersion</key><string>${APP_VERSION}</string>
  <key>CFBundleInfoDictionaryVersion</key><string>6.0</string>
  <key>LSMinimumSystemVersion</key><string>${MIN_MACOS}</string>
  <key>NSHighResolutionCapable</key><true/>
  <!-- REQUIRED on macOS 15+. Without a usage description the system does not ask the
       user about local network access at all: it denies it outright, the app never
       appears in System Settings > Privacy & Security > Local Network, and there is no
       way to grant it. Everything the app does depends on reaching the comma over the
       LAN, so leaving these out breaks the entire app on a modern macOS. -->
  <key>NSLocalNetworkUsageDescription</key>
  <string>Comma Sync finds your comma device on your local network to download and stitch its dashcam footage. Your footage stays on your computer.</string>
  <!-- The comma advertises itself over Bonjour as an SSH host; this is how it is found
       without needing to know its IP, which changes on every connect. -->
  <key>NSBonjourServices</key>
  <array><string>_ssh._tcp</string></array>
</dict>
</plist>
PLIST

# Signing identity. macOS remembers privacy permissions (the external footage drive, the
# local network) against an app's signature. An ad-hoc signature is a hash of the exact
# binary, so every rebuild looks like a new app and macOS asks for access all over again.
# A build made on a Mac therefore signs with a stable local identity instead — a private
# certificate created once, kept in its own keychain outside the repository — so the
# app's identity ("this bundle id, signed by that certificate") survives rebuilds and a
# permission granted once stays granted. SIGN_IDENTITY overrides it (e.g. a Developer ID);
# CI builds, and any failure here, stay ad-hoc as before.
SIGN_ARGS=(-s -)
SIGN_CN="Comma Sync Local Signing"
local_identity() {
  local dir="$HOME/Library/Application Support/CommaSyncBuild"
  local kc="$dir/signing.keychain-db" pass
  mkdir -p "$dir" && chmod 700 "$dir"
  if [ ! -f "$kc" ]; then
    echo "==> Creating a local code-signing identity (once per Mac) in $dir"
    local tmp; tmp="$(mktemp -d)"
    head -c 24 /dev/urandom | base64 | tr -d '/+=' > "$dir/keychain-pass"; chmod 600 "$dir/keychain-pass"
    printf '[req]\ndistinguished_name=dn\nx509_extensions=ext\nprompt=no\n[dn]\nCN=%s\n[ext]\nbasicConstraints=critical,CA:false\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=critical,codeSigning\n' "$SIGN_CN" > "$tmp/cert.cnf"
    openssl req -x509 -newkey rsa:2048 -nodes -keyout "$tmp/key.pem" -out "$tmp/cert.pem" -days 7300 -config "$tmp/cert.cnf" 2>/dev/null &&
      { openssl pkcs12 -export -legacy -inkey "$tmp/key.pem" -in "$tmp/cert.pem" -out "$tmp/id.p12" -passout pass:p 2>/dev/null ||
        openssl pkcs12 -export -inkey "$tmp/key.pem" -in "$tmp/cert.pem" -out "$tmp/id.p12" -passout pass:p 2>/dev/null; } &&
      security create-keychain -p "$(cat "$dir/keychain-pass")" "$kc" &&
      security set-keychain-settings "$kc" &&   # no auto-lock
      security unlock-keychain -p "$(cat "$dir/keychain-pass")" "$kc" &&
      security import "$tmp/id.p12" -k "$kc" -P p -T /usr/bin/codesign -x >/dev/null &&
      security set-key-partition-list -S apple-tool:,apple: -s -k "$(cat "$dir/keychain-pass")" "$kc" >/dev/null
    local ok=$?
    rm -rf "$tmp"   # the private key lives only inside the keychain
    [ $ok = 0 ] || { rm -f "$kc"; return 1; }
  fi
  pass="$(cat "$dir/keychain-pass" 2>/dev/null)" || return 1
  security unlock-keychain -p "$pass" "$kc" 2>/dev/null || return 1
  SIGN_ARGS=(--keychain "$kc" -s "$SIGN_CN")
}
if [ -n "${SIGN_IDENTITY:-}" ]; then
  SIGN_ARGS=(-s "$SIGN_IDENTITY")
elif [ -z "${CI:-}" ]; then
  local_identity || { echo "    (local signing identity unavailable — signing ad-hoc)"; SIGN_ARGS=(-s -); }
fi

# Sign the nested executables FIRST, then the app around them, so they're covered by the
# app's signature as nested code rather than as loose resources. A real identity
# (SIGN_IDENTITY, e.g. a Developer ID) also gets the hardened runtime and a secure
# timestamp, which notarization requires; the local identity and ad-hoc builds don't need
# them and can't get a timestamp offline.
EXTRA_SIGN=()
[ -n "${SIGN_IDENTITY:-}" ] && EXTRA_SIGN=(--options runtime --timestamp)
sign_all() {
  local f
  for f in "${BUNDLED_TOOLS[@]+"${BUNDLED_TOOLS[@]}"}" "$APP/Contents/MacOS/comma-sync"; do
    codesign --force "$@" "$f" 2>/dev/null || return 1
  done
  codesign --force "$@" "$APP" 2>/dev/null
}
if ! sign_all "${SIGN_ARGS[@]}" "${EXTRA_SIGN[@]+"${EXTRA_SIGN[@]}"}"; then
  # Asked for a real identity: a release must not quietly go out without it.
  [ -z "${SIGN_IDENTITY:-}" ] || { echo "!! signing with SIGN_IDENTITY failed" >&2; exit 1; }
  echo "    (signing failed — falling back to ad-hoc)"
  sign_all -s - || true
fi

# Optional: notarize (needs a Developer ID in SIGN_IDENTITY and a notarytool keychain
# profile, made once with `xcrun notarytool store-credentials`). A notarized app opens on
# any Mac without the "unidentified developer" warning. NOTARY_KEYCHAIN says which keychain
# holds the profile, when it isn't the login one.
#
# A Developer ID signature shows the certificate owner's name (a person's legal name, or an
# organization's) to anyone who inspects the app. There is no way to hide it.
if [ -n "${NOTARY_PROFILE:-}" ] && [ -n "${SIGN_IDENTITY:-}" ]; then
  echo "==> Notarizing (profile $NOTARY_PROFILE)"
  ZIP="$(mktemp -d)/app.zip"
  ditto -c -k --keepParent "$APP" "$ZIP"
  xcrun notarytool submit "$ZIP" --keychain-profile "$NOTARY_PROFILE" \
    ${NOTARY_KEYCHAIN:+--keychain "$NOTARY_KEYCHAIN"} --wait
  xcrun stapler staple "$APP"
  rm -f "$ZIP"
fi
# A bundle downloaded from GitHub carries a quarantine flag on every file inside it,
# which keeps Gatekeeper rejecting an ad-hoc signed app. Clear it on locally built ones.
xattr -dr com.apple.quarantine "$APP" 2>/dev/null || true

echo "==> Done. Built: $APP ($BUNDLE_ID $APP_VERSION)"
[ ${#BUNDLED_TOOLS[@]} -gt 0 ] || echo "    Needs ffmpeg/ffprobe installed (brew install ffmpeg)."
