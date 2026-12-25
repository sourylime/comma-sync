**Comma Sync 2.0.2** makes your videos faster and fixes a search that could get stuck.

### Faster

- **Stitching takes about a third less time.** A drive's cameras are now done at the same time
  when your footage is on one disk. A 16-minute drive took 6.7 seconds instead of 9.8 on a recent
  Mac. The videos are exactly the same as before.
- **Less work for your computer while downloading**, and fewer logins to your comma when it
  fetches several drives.
- **H.265 for the extra videos**, if you want it: **Settings → Outputs → Video format**. On a Mac
  the combined, vertical and 360° videos are done in about two thirds of the time. H.264 is still
  the default, because it plays on nearly everything.

### Fixed

- **Finding your comma no longer gets stuck** on another device that takes the connection and then
  never answers.

### Settings window

- It opens large enough to show every page without scrolling, and you can make it any size.

**Updating?** Install it over the version you have. Your folders and choices are kept.

New in 2.0.1, a few hours earlier: rebuilding an older drive makes its trip map too. Coming from
1.3.0 or older? See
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
