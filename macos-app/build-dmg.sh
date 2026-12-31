#!/usr/bin/env bash
#
# Put a finished macOS app in a disk image, next to a link to Applications to drag it to, and check
# what came out.
#
#   bash macos-app/build-dmg.sh "Comma Sync.app" OUT.dmg
#
# With SIGN_IDENTITY and NOTARY_PROFILE set (see build.sh) the image is signed and notarized as well.
set -euo pipefail
usage='usage: build-dmg.sh APP OUT.dmg'
APP="${1:?$usage}"; OUT="${2:?$usage}"
[ -f "$APP/Contents/Info.plist" ] || { echo "!! $APP isn't an app" >&2; exit 1; }
NAME="$(basename "$APP" .app)"
T="$(mktemp -d)"; mkdir "$T/in" "$T/seen"
mounted=""
clean() { [ -z "$mounted" ] || hdiutil detach -quiet "$T/seen" || hdiutil detach -quiet -force "$T/seen" || true; rm -rf "${T:?}"; }
trap clean EXIT

ditto "$APP" "$T/in/$NAME.app"
ln -s /Applications "$T/in/Applications"
# LZMA: much smaller than the usual kind, and every macOS this app runs on opens it. hdiutil now and then
# finds its own temporary disk busy, more so on a loaded build machine.
for try in 1 2 3 4 5; do
  hdiutil create -quiet -ov -fs HFS+ -volname "$NAME" -srcfolder "$T/in" -format ULMO "$T/made.dmg" && break
  [ $try -lt 5 ] || { echo "!! the disk image couldn't be made" >&2; exit 1; }
  echo "    busy, trying again"; sleep $((try * 3))
done
if [ -n "${SIGN_IDENTITY:-}" ]; then
  codesign --force --timestamp -s "$SIGN_IDENTITY" "$T/made.dmg"
  if [ -n "${NOTARY_PROFILE:-}" ]; then
    xcrun notarytool submit "$T/made.dmg" --keychain-profile "$NOTARY_PROFILE" ${NOTARY_KEYCHAIN:+--keychain "$NOTARY_KEYCHAIN"} --wait
    xcrun stapler staple "$T/made.dmg"
  fi
fi

# What someone who opens it gets.
hdiutil verify -quiet "$T/made.dmg"
hdiutil attach -quiet -readonly -nobrowse -noautoopen -mountpoint "$T/seen" "$T/made.dmg"; mounted=1
diff -r "$APP" "$T/seen/$NAME.app" >/dev/null || { echo "!! the app in the image isn't the one that went in" >&2; exit 1; }
codesign --verify --deep --strict "$T/seen/$NAME.app"
[ "$(readlink "$T/seen/Applications")" = /Applications ] || { echo "!! no link to Applications" >&2; exit 1; }
mv -f "$T/made.dmg" "$OUT"
echo "==> Done. Built: $OUT ($(du -h "$OUT" | cut -f1 | tr -d ' '))"
