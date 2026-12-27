**Comma Sync 2.0.3** makes the trip maps right, makes the videos faster, and needs one tool less.

### Trip maps

- **The start and end of a drive are in the right place.** They could be off by several streets.
- **Streets no longer go missing.** One dropped connection was enough to leave a map blank. Now it
  tries again, and maps you already have without streets get them at the end of your next sync.
- **Redo Maps** makes the maps of finished drives again, as long as the drives are still on your
  comma. Select them under **Index Drives**.

### Faster

- **Making a drive's videos takes about half the time.** A 16-minute drive went from 6.4 to 3.4
  seconds on a recent Mac.
- **New extra videos no longer download the drive again.** They're made from the videos you
  already have.
- **Extra videos come one at a time, the quickest first**, so there's something to watch sooner.
- **The video format is chosen for you:** H.264 or H.265, whichever your computer makes faster.
  You can still pick one under **Settings → Outputs**.

### The app

- **Drives that are only on your comma have a picture too.**
- **The list of drives reloads each time you open it.** You can turn that off under
  **Settings → Display**.
- **Windows keep their size** on Windows and Linux, also after an update.
- **zstd is no longer needed** on any system. If you installed it only for Comma Sync, you can
  remove it.

### Fixed

- **Windows: one-click updates.** They didn't work in 2.0 to 2.0.2. **If you're on Windows, download
  this version yourself once.** From then on the Update button works.
- **Linux: the AppImage** opens on Debian 13 and other systems that aren't brand new.
- **Windows:** a video added to a known drive shows up in the list right away.

**Updating?** Install it over the version you have. Your folders and choices are kept. Coming from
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
