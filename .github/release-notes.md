**Comma Sync 2.1.1** makes setting up easier: no terminal, and nothing else to install.

### Easier to set up

- **Connect your comma without the terminal.** If your computer has no SSH key yet, the app makes one,
  copies it, and opens the page on GitHub where it goes. A key you already have is used as it is.
- **ffmpeg is included on Windows, with the AppImage and with the `.rpm`.** If your computer has its own,
  the app uses that one, as long as it can make these videos.
- **On a Mac**, the app now comes as a disk image: open it and drag Comma Sync to Applications.

**Updating?** Click **Update** in the app if you turned that on, or install this over the version you
have. Your folders and choices are kept. **On Windows with 2.0, 2.0.1 or 2.0.2**, download it
yourself once: the Update button works from 2.0.3 on. New here? See
[what 2.1 brought](https://github.com/sourylime/comma-sync/releases/tag/v2.1).

<sub>Thanks to [prmichaelsen](https://github.com/prmichaelsen) for suggesting all three.</sub>

### Which file do I need?

| Your computer | File |
|---|---|
| **macOS 14 or newer** | `Comma-Sync-macOS.dmg` |
| **Windows** | the file ending in `-setup.exe` |
| **Linux** | `.deb`, `.rpm`, or `.AppImage` |

- **macOS:** the first time, go to **System Settings → Privacy & Security** and click
  **Open Anyway**.
- **Windows:** if SmartScreen appears, click **More info → Run anyway**.
- **Linux:** with the `.rpm` or the AppImage, videos may not play inside the app; they still open in your
  usual player.

[Step-by-step instructions](https://github.com/sourylime/comma-sync#install) ·
[Report a problem](https://github.com/sourylime/comma-sync/issues)

<sub>You don't need the other files. `Comma-Sync-macOS.zip` is what the Mac app updates itself with. The
`SHA256SUMS` files are for checking a download. The two `ffmpeg-source.tar` files are the source code of the
ffmpeg inside the apps, which its license asks for.</sub>
