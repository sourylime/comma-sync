**Comma Sync 2.1** plays your drives in the app, with the map beside the video, and puts everything
into one window.

### Watch your drives

- **A Viewer for every drive.** Point at a drive in the list and click the play button on its
  picture. Change cameras while it plays.
- **The map follows along** and shows where the car was and how fast. Click the route to jump to
  that moment.
- **Look around in 360° and 180° videos** by dragging the picture. No headset needed.
- **Share a clip:** 15 seconds to 2 minutes, in full quality or smaller.
- **Drives start playing when you open them.** You can switch that off under
  **Settings → Display**.

### One window

- **Sync, Drives, Viewer and Settings are always on the left**, in place of separate windows.
- **The list shows which extra videos each drive has.**
- **A second progress bar** appears when two things happen at once.

### Quicker extra videos

- **If your videos are on a network drive**, extra videos are now made on your computer and copied
  over while the next one is made. The temporary copies are deleted by themselves.
- **You can watch each one as soon as it's done**, while the rest are still being made.
- **Re-stitching keeps the videos that are already there and good**, and makes only what's missing.
- **Trip maps come right after the normal videos**, before the slower extra ones.

### Fixed

- **Automatic syncing** missed the drive you had just finished. It now comes back for it.
- **Some drives were listed as "no audio"** although they have sound.
- **The combined video of some long drives** was refused for a missing tenth of a second.
- **A warning about drives the comma would delete soon** stayed when the comma wasn't there.
- **Nothing keeps running** after you press Stop or quit.
- **An app that's always open** now tells you about a new version within about 2 hours, if
  **Automatically check for updates** is on.
- **The AppImage couldn't make videos on newer Linux systems.** Now it can.

The folder for raw footage is now called **Temporary files**. It's still the same folder.

**Updating?** Click **Update** in the app if you turned that on, or install this over the version you
have. Your folders and choices are kept. **On Windows with 2.0, 2.0.1 or 2.0.2**, download it
yourself once: the Update button works from 2.0.3 on. Coming from 1.3.0 or older? See
[everything that's new in 2.0](https://github.com/sourylime/comma-sync/releases/tag/v2.0).

<sub>Offline maps: [VersaTiles](https://versatiles.org), © [OpenStreetMap](https://www.openstreetmap.org/copyright) contributors.</sub>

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
- **Linux:** the `.deb` installs ffmpeg for you. On Fedora: `sudo dnf install ffmpeg`. With the `.rpm` or
  the AppImage, videos may not play inside the app; they still open in your usual player.

[Step-by-step instructions](https://github.com/sourylime/comma-sync#install) ·
[Report a problem](https://github.com/sourylime/comma-sync/issues)

<sub>The `SHA256SUMS` files are for checking a download. `Comma-Sync-macOS-ffmpeg-source.tar` is the
source code of the ffmpeg inside the macOS app, which its license asks for. You don't need
either to use the app.</sub>
