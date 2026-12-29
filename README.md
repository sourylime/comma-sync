# Comma Sync

[![CI](https://github.com/sourylime/comma-sync/actions/workflows/ci.yml/badge.svg)](https://github.com/sourylime/comma-sync/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Get the dashcam footage off your [comma](https://comma.ai) and turn every drive into videos you
can watch, with sound. It works over your own network, and your videos are never uploaded
anywhere.

**[Download for macOS, Linux or Windows](https://github.com/sourylime/comma-sync/releases/latest)**
· [How to install](#install) · [What's new in 2.0](#whats-new-in-20)

![Comma Sync finding drives, downloading them and making the videos](docs/demo.gif)

*The pictures on this page show example drives.*

## What it does

- **Finds your comma by itself** when it's on the same network as your computer.
- **Downloads only new drives**, checks every file against the comma's copy, and carries on where
  it stopped if the connection drops.
- **Makes one video per camera** (road, wide and driver) for each drive, with the microphone's
  sound in sync.
- **Lists every drive** on the comma and on your computer, and shows which ones are synced.
- **Makes extra videos** if you want them: several cameras in one picture, 360° or 180° for VR
  headsets, or vertical for phones.
- **Draws a map of each drive**, if you turn that on.

| Your drives | A sync at work |
|:---:|:---:|
| ![The list of drives, on the computer and on the comma](docs/screenshot-index.png) | ![A sync making the extra videos while the individual ones can be watched](docs/screenshot-sync.png) |

## What's new in 2.0

- **A new layout.** Your choices are on the left and progress is on the right, in a window of any
  size. The list of drives has its own window, and the options you set once are under
  **Settings…**, including a light or dark look.
- **Change your mind mid-sync.** Tick or untick extra videos, or switch to downloading everything
  first, while a sync is running. It follows along from the next step.
- **Sharper 360° videos, and new 180° ones.** Up to 8K, four times the picture of before. Choose
  which cameras to see, and a lower quality if your computer is slow.
- **Watch sooner.** With **Individual videos first**, a switch next to the extra videos, every
  drive's normal videos are made before the slower extra ones.
- **Trip maps.** A map of each drive that opens in any PDF viewer, light or dark. Download the
  states or countries you drive in, and it works without the internet.
- **Choose your cameras.** Leaving one out makes the download about a third shorter.
- **Choose the order.** Oldest first, newest first, or drag the drives into any order. Drives the
  comma is about to delete go first.
- **Automatic syncing.** Leave the app open and it can fetch new drives whenever the car gets
  home.
- **One-click updates**, if you turn them on.
- **Faster and safer.** Looking through a big library again takes a second or two, downloads use
  several connections, and every file is checked.

Updating from an older version? Install 2.0 over it. Your folders and choices are kept.

## Install

**1. Download the app** from the
[latest release](https://github.com/sourylime/comma-sync/releases/latest), under **Assets**:

| Your computer | File |
|---|---|
| macOS 14 or newer | `Comma-Sync-macOS.zip` |
| Windows 10 or 11 | the file ending in `-setup.exe` |
| Linux | `.deb` (Debian, Ubuntu), `.rpm` (Fedora), or `.AppImage` (any) |

**2. Open it.** The app is free and isn't signed with a paid certificate, so your computer asks
once whether you trust it.

- **macOS:** unzip it, drag **Comma Sync** to Applications and open it. When macOS stops it, go to
  **System Settings → Privacy & Security**, scroll down and click **Open Anyway**.
- **Windows:** run the installer. If SmartScreen appears, click **More info → Run anyway**.
- **Linux:** install the package, for example `sudo apt install ./Comma.Sync_*_amd64.deb`. For the
  AppImage, make it executable with `chmod +x` and run it.

**3. On Windows, Fedora or with the AppImage, get ffmpeg**, the free tool that makes the videos.
Skip this on a Mac, where it's inside the app, and with the `.deb`, which installs it for you.

- **Windows:** `winget install Gyan.FFmpeg`, then close and reopen Comma Sync
- **Fedora:** `sudo dnf install ffmpeg`
- **AppImage on Debian or Ubuntu:** `sudo apt install ffmpeg`

## Connect your comma (once)

The comma only lets in computers it knows. It learns them from a
[GitHub](https://github.com) account, which is free.

1. **Make a key.** Open Terminal (on Windows: PowerShell), run this, and press Return at every
   question. Skip it if you already have a key.
   ```
   ssh-keygen -t ed25519
   ```
2. **Copy the public half of it:**
   - macOS: `pbcopy < ~/.ssh/id_ed25519.pub`
   - Windows: `Get-Content $env:USERPROFILE\.ssh\id_ed25519.pub | Set-Clipboard`
   - Linux: `cat ~/.ssh/id_ed25519.pub`, then select and copy the line it shows
3. **Add it to GitHub:** go to [github.com/settings/keys](https://github.com/settings/keys), click
   **New SSH key**, paste, and save.
4. **On the comma:** go to **Settings → Developer**, turn on **SSH**, and enter your GitHub
   username.

The other file, `id_ed25519` without `.pub`, is the private half. Never share that one.

## Sync your drives

1. Turn the comma on and put it on the same Wi-Fi as your computer.
2. Open Comma Sync and choose where to save your videos.
3. Click **Index Drives** to see what's there.
4. Click **Sync New** for everything you don't have yet, or pick drives and click **Download
   Selected**.

Comma Sync remembers which comma is yours. If one it hasn't used before answers, nothing is copied
from it until you click **Use This Comma** in **Index Drives**. A reinstalled comma is still yours.

With **Download all drives first, then stitch** on in Settings, you can unplug the comma once the
downloads are complete, and your computer makes the videos on its own. It's on unless you turn it
off. With it off, each drive's videos are made before the next drive is downloaded, so leave the
comma connected until the sync is done.

## Extra videos

Tick these in the main window, before or during a sync.

| Video | What you get | Cameras it needs |
|---|---|---|
| **Combined** | Two or three cameras in one picture, arranged how you like | any two |
| **360/180** | A video to look around in, for VR headsets | depends on the view, see below |
| **Vertical** | Wide and driver cameras stacked, for phones | wide and driver |

On Windows and Linux, an NVIDIA graphics card makes them when it can. If you have more than one
card, choose which under **Settings → Outputs**.

They can also be made later from the normal videos you already have, without downloading anything
again. That works even for drives that are long gone from the comma.

Once you tick one, an **Individual videos first** switch appears below them. It makes every
drive's normal videos before any of these, so you can start watching sooner. Turn it off to finish
one drive at a time.

### 360/180 for VR headsets

Choose what you see when you put the headset on:

| View | What's in it | Cameras it needs |
|---|---|---|
| **360° all around** | The road in front of you and the cabin behind you | all three |
| **180° driver** | The driver camera in front of you | driver |
| **180° wide** | The wide camera in front of you | wide |
| **180° wide + road** | The wide camera, with the sharper road camera laid over its center | wide and road |

And how good it should look:

| Quality | 360° | 180° | Good for |
|---|---|---|---|
| **Best** (the default) | 8192 × 4096 | 4096 × 4096, or 5760 × 5760 for wide + road | recent headsets |
| **High** | 5760 × 2880 | 2880 × 2880 | saving time and space |
| **Standard** | 4096 × 2048 | 2048 × 2048 | older headsets |
| **Low** | 2880 × 1440 | 1440 × 1440 | slow computers |

**Best** takes about as long to make as the drive itself on a recent Mac, and many times longer on
an older computer. A 360° video takes up to 45 GB per hour of driving in **Best**, and about 14 GB
in **Standard**.

## Trip maps

![A trip map of an example drive from EPCOT to Epic Universe in Orlando](docs/trip-map.png)

*An example drive from EPCOT to Epic Universe in Orlando.*

Turn them on under **Settings → Maps**. Each drive gets a map as a PDF, light, dark or both,
and a `.gpx` file with the exact track for mapping apps.

To have the streets without the internet, download the states or countries you drive in on the same
page (most US states are 100 to 300 MB). For drives outside them the streets come from
[OpenFreeMap](https://openfreemap.org), which sees the area it's asked for but never your track.

To make maps again, click **Index Drives**, select the drives, and click **Redo Maps**. Only maps
from version 2.0.2 or older need the comma for that, to correct their start and end.

## Updates

The app tells you when there's a new version. Turn on **Install updates for me** under
**Settings → About**, and one click plus a confirmation downloads it, checks it, and reopens the
app. It's off unless you turn it on.

## If something goes wrong

- **The comma isn't found.** Check that it's on, on the same Wi-Fi, and that SSH is still enabled.
  If the app still can't find it, enter its address under **Settings → Connection**. The address is
  on the comma's screen, under **Settings → Network → Advanced**, and looks like `192.168.1.50`.
- **The comma keeps restarting during a download.** It isn't getting enough power. Keep the engine
  running or use a strong USB-C charger, or turn on **Limit speed for weak power sources** under
  **Settings → Connection**. The app picks up where it left off.
- **Downloads are slow.** The comma's Wi-Fi is the limit. Download fewer cameras, or
  connect your computer to the router with a cable.
- **No Wi-Fi around?** A phone hotspot works, and doesn't use your mobile data.

Anything else? [Open an issue](https://github.com/sourylime/comma-sync/issues).

## More

- Tested on a comma 3X with [sunnypilot](https://github.com/sunnypilot/sunnypilot). It should work
  with openpilot and other forks that store drives the same way.
- [Command line and technical details](docs/advanced.md)
- [Roadmap](ROADMAP.md). Pull requests are welcome.

[MIT license](LICENSE) © sourylime. Do whatever you like with it; there's no warranty.

Donations are completely optional and appreciated. Bitcoin: **[BITCOIN ADDRESS TO BE ADDED]**
