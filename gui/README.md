# Comma Sync for Linux and Windows

The desktop app for **Linux and Windows**: a [Tauri](https://tauri.app) shell around the shared
[`core`](../core), with the same layout and options as the macOS app
([`../macos-app`](../macos-app), which is native SwiftUI). To install it, see the
[main README](../README.md#install).

## Layout

```
gui/
  src/                 the pages (no bundler: plain modules on Tauri's global API)
    app.html  app.js             the window: the pages' names on the left, and the Viewer
    index.html  main.js          Sync: folders, cameras, extra videos, the run
    drives.html  drives.js       Drives: the list, and putting a sync in order
    settings.html  settings.js   Settings
    common.js  drawings.js       settings, what the core is told, wording, icons
    theme.js  styles.css
  src-tauri/           the Rust shell
    src/main.rs        the window, tray, dialogs, quitting
    src/jobs.rs        running the core: syncs, scans, logs, the update check
    src/viewer.rs      the core's viewer, and opening, showing and saving its files
    src/sizes.rs       the window comes back at the size it was left at
    src/system.rs      which ffmpeg is used, folders, notifications, battery, thumbnails, opening at login
```

There is one window. Sync, Drives and Settings are pages in frames of it, which stay as they were
left. The Sync page is always there (closed to the tray, the window is only hidden) and keeps track
of the run; the others show what it tells them. The Viewer's page comes from the core
([`core/viewer`](../core/viewer)), from an address on this computer that is new every time. Where the
web view can't play H.265, the core makes H.264 of it while it is watched. Settings live in the web view's `localStorage`,
under the names 1.3.0 used, so updates keep them.

The core is found through `$COMMA_SYNC_BIN`, then next to the app (where the installers put
it), then on `PATH`. Its `--json` lines go to the Sync page as they come. A run is stopped by
closing the core's standard input, which works the same on both systems.

## Build it yourself

You need Rust, Go, the [Tauri v2 prerequisites](https://tauri.app/start/prerequisites/) for your
system (on Debian and Ubuntu: `libwebkit2gtk-4.1-dev libgtk-3-dev librsvg2-dev patchelf
libayatana-appindicator3-dev`), and `ffmpeg`/`ffprobe` to run it.

```bash
cargo install tauri-cli --version '^2'      # once
triple="$(rustc -vV | sed -n 's/^host: //p')"
( cd core && go build -o "../gui/src-tauri/binaries/comma-sync-$triple" . )   # add .exe on Windows
cd gui/src-tauri
cargo test
cargo tauri dev          # run it
cargo tauri build        # or make the installers
```

The installers for Windows, the AppImage and the `.rpm` have ffmpeg inside. `build-ffmpeg.sh` makes it
from source, with only what the app uses, and `tauri.ffmpeg.conf.json` packs it. Put `app/` of what it
makes at `src-tauri/ffmpeg/` and add `--config tauri.ffmpeg.conf.json`. The computer's own ffmpeg is used
first, if it can read H.265 and has x264.

`build-linux-deb.sh` builds the Linux `.deb` in a container instead. With `BETA=1` it is a
separate "Comma Sync Beta" that keeps its own settings, next to the installed app.
