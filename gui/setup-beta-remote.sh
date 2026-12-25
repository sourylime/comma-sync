#!/bin/sh
# Runs ON the test machine. Unpacks the beta and registers it in the menu.
#
# Only usr/ is replaced. bin/ holds the hand-built ffmpeg (NVENC against the 470
# legacy driver) and MUST survive a rebuild — wiping the whole directory would
# silently drop the GPU toolchain and move the beta back onto the distro ffmpeg
# without saying so.
set -e
BETA="$HOME/comma-sync-beta"

mkdir -p "$BETA"
rm -rf "$BETA/usr"
dpkg-deb -x /tmp/comma-sync-beta.deb "$BETA"
rm -f /tmp/comma-sync-beta.deb

cat > "$BETA/run-beta.sh" <<'LAUNCHER'
#!/bin/sh
# Puts the hand-built ffmpeg ahead of the distro one FOR THIS APP ONLY, so
# nothing else on the system changes. Falls back silently when it isn't built.
BETA="$HOME/comma-sync-beta"
if [ -x "$BETA/bin/ffmpeg" ]; then
  PATH="$BETA/bin:$PATH"
  export PATH
fi
# "Open at login" starts this script, not the program, so the beta keeps its ffmpeg.
COMMA_SYNC_LAUNCHER="$BETA/run-beta.sh"
export COMMA_SYNC_LAUNCHER
exec "$BETA/usr/bin/comma-sync-beta-gui" "$@"
LAUNCHER
chmod +x "$BETA/run-beta.sh"

# The beta used to share its settings with the installed app. Now it has its own, which start
# as a copy of those.
SHARE="${XDG_DATA_HOME:-$HOME/.local/share}"
if [ ! -d "$SHARE/ai.comma.sync.gui.beta" ] && [ -d "$SHARE/ai.comma.sync.gui" ]; then
  cp -a "$SHARE/ai.comma.sync.gui" "$SHARE/ai.comma.sync.gui.beta"
fi

mkdir -p "$HOME/.local/share/applications" "$HOME/.local/share/icons/hicolor/128x128/apps"
cp -f "$BETA/usr/share/icons/hicolor/128x128/apps/comma-sync-beta-gui.png" \
      "$HOME/.local/share/icons/hicolor/128x128/apps/" 2>/dev/null || true

cat > "$HOME/.local/share/applications/comma-sync-beta.desktop" <<DESK
[Desktop Entry]
Type=Application
Name=Comma Sync Beta
GenericName=Dashcam footage sync (GPU test build)
Comment=Beta build for testing GPU rendering
Exec=$BETA/run-beta.sh
Icon=comma-sync-beta-gui
Terminal=false
Categories=AudioVideo;Video;
StartupWMClass=comma-sync-beta-gui
StartupNotify=true
DESK

update-desktop-database "$HOME/.local/share/applications" 2>/dev/null || true
gtk-update-icon-cache -f -t "$HOME/.local/share/icons/hicolor" 2>/dev/null || true
echo "beta installed at $BETA"
[ -x "$BETA/bin/ffmpeg" ] && echo "custom ffmpeg: present" || echo "custom ffmpeg: not built (using distro ffmpeg)"
