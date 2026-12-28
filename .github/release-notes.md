**Comma Sync 2.0.4** makes trip maps work without the internet, and shows how far a sync is in a
size you can read from across the room.

### Trip maps without the internet

- **Download the maps you need** under **Settings → Maps**: single US states, whole countries,
  continents, or the entire world. Most US states are 100 to 300 MB. You can stop a download and
  go on with it later.
- **What you downloaded is sorted by continent, country and region**, folded up until you open it.
- **Comma Sync notices when there are newer maps:** a dot on **Settings…**, and **Update** next to
  each one, or **Update All**. A green tick says that everything is up to date.
- After that, **trip maps have their streets with no internet at all**, for example when your
  computer is on a hotspot with just the comma.
- **Maps you already have without streets** get them at the end of your next sync, or right away
  with **Redo Maps**.

### Redo Maps

- **It uses the track that's already in your drive's folder**, so it takes a moment and doesn't
  need the comma. Only tracks from 2.0.2 or older are fetched from the comma once more, to correct
  their start and end.
- **It never replaces a map that has streets with one that has none.**

### Progress you can see at a glance

- **Every step in a row:** Download, Stitch, Extras and Maps, with a tick on the ones that are done.
- **A large percentage**, and larger words for the drive, the speed and the time left. All of it
  grows with the window.
- **Making the maps shows its progress too.**

The settings for trip maps moved from **Settings → Outputs** to **Settings → Maps**.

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
- **Linux:** the `.deb` installs ffmpeg for you. On Fedora: `sudo dnf install ffmpeg`

[Step-by-step instructions](https://github.com/sourylime/comma-sync#install) ·
[Report a problem](https://github.com/sourylime/comma-sync/issues)

<sub>The `SHA256SUMS` files are for checking a download. `Comma-Sync-macOS-ffmpeg-source.tar` is the
source code of the ffmpeg inside the macOS app, which its license asks for. You don't need
either to use the app.</sub>
