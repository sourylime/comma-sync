**Comma Sync 2.0.1** is a small update that fixes trip maps for drives you already have.

### Fixed

- **Trip maps for drives you made earlier.** Rebuilding a drive after its raw footage was gone
  skipped the map. Now the map is made from the GPS track (`.gpx`) next to the drive's videos, so
  your comma doesn't need to be connected. Drives fetched for the first time already got theirs.

**To add maps to older drives:** turn on trip maps under **Settings → Outputs**, open the list of
drives, and click **Rebuild**. It works for every drive that has a `.gpx` file in its folder.

**Updating?** Install it over the version you have. Your folders and choices are kept.

Coming from 1.3.0 or older? See
[everything that's new in 2.0](https://github.com/sourylime/comma-sync/releases/tag/v2.0).

### Which file do I need?

| Your computer | File |
|---|---|
| **macOS 14 or newer** | `Comma-Sync-macOS.zip` |
| **Windows** | the file ending in `-setup.exe` |
| **Linux** | `.deb`, `.rpm`, or `.AppImage` |

- **macOS:** the first time, go to **System Settings → Privacy & Security** and click
  **Open Anyway**.
- **Windows:** if SmartScreen appears, click **More info → Run anyway**. You also need ffmpeg:
  `winget install Gyan.FFmpeg`
- **Linux:** the `.deb` installs ffmpeg for you. On Fedora: `sudo dnf install ffmpeg`

[Step-by-step instructions](https://github.com/sourylime/comma-sync#install) ·
[Report a problem](https://github.com/sourylime/comma-sync/issues)

<sub>The `SHA256SUMS` files are for checking a download. `Comma-Sync-macOS-ffmpeg-source.tar` is the
source code of the ffmpeg inside the macOS app, which its license asks for. You don't need
either to use the app.</sub>
