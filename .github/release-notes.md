**Comma Sync 2.0** gets the dashcam footage off your comma and turns every drive into videos you
can watch, with sound. This is the biggest update so far, and macOS, Linux and Windows all get
the same app.

**Updating from 1.3.0 or older?** Install it over the old version. Your folders and choices are
kept.

### New

- **A new layout.** Choices on the left, progress on the right, in a window of any size. The list
  of drives has its own window, and the options you set once are under **Settings…**
- **Change your mind mid-sync.** Tick or untick extra videos, or switch to downloading everything
  first, while a sync is running. It follows along from the next step, with no restart.
- **Individual videos first.** Every drive's normal videos are made before the slower extra ones,
  so you can start watching sooner. The switch is next to the extra videos in the main window.
- **180° videos for VR headsets**, next to the 360° one: the driver camera, the wide camera, or the
  wide one with the sharper road camera laid over its center.
- **Much sharper 360° videos.** Up to 8K, four times the picture of before. **Best** is the
  default and takes the longest; pick High, Standard or Low if your computer is slow.
- **Trip maps.** A map of each drive as a PDF that opens anywhere, light, dark or both, plus a
  `.gpx` file with the exact track. Off until you turn it on.
- **Choose your cameras.** Leaving one out makes the download about a third shorter.
- **Choose the order.** Oldest first, newest first, or drag the drives into any order. Drives the
  comma is about to delete go first.
- **Automatic syncing** when the car gets home, if you turn it on.
- **One-click updates**, if you turn them on: from the next version, one click and one
  confirmation download it, check it, and reopen the app.
- **Light or dark**, or the same as your computer.

### Faster

- Looking through your drives again takes a second or two, even on a network drive. The first look
  shows how far it is.
- Downloads use up to three connections, and a dropped one carries on where it stopped.
- Your comma is found sooner.
- On Windows and Linux, an NVIDIA graphics card makes the extra videos when it can. With more than
  one card, choose which in Settings.
- Extra videos are made at the same time instead of one after another.

### Safer

- Every file is checked against the comma's own copy.
- The app warns you when the drive for your footage isn't connected or doesn't have enough room.
- The computer stays awake during a sync, and stopping one leaves no half-finished videos.
- It only searches networks your comma has been on before, unless you ask it to.

### Easier to follow

- Every network your computer is on is searched for your comma, not just the first one. If it still
  isn't found, you can enter its address in Settings.
- Time left, free space, and a notification when the downloads and the videos are done.
- On a Mac there's nothing else to install: ffmpeg is now inside the app.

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
