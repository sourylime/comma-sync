# Command line and technical details

You don't need any of this to use the app. It's for running Comma Sync from a terminal, and for
anyone curious about how it works. Everything else is in the [README](../README.md).

- [Commands](#commands)
- [Settings](#settings)
- [How downloads are checked](#how-downloads-are-checked)
- [How the videos are made](#how-the-videos-are-made)

## Commands

The apps for macOS, Linux and Windows all run the same engine, a single program written in Go
([`core/`](../core)). It works from a terminal too:

| Command | What it does |
|---------|--------------|
| `comma-sync discover` | Find the comma and print its IP |
| `comma-sync list` | List drives on this computer + still on the comma |
| `comma-sync sync` | Download new drives and stitch them |
| `comma-sync batch <route…>` | Process several drives in one run (all transfers, then all stitches) |
| `comma-sync download <route>` | Download one drive's chunks only, no stitching |
| `comma-sync restitch <route>` | Make the videos one drive doesn't have yet; good ones are kept (re-downloads anything missing) |
| `comma-sync maps <drive...>` | Make the trip maps of finished drives again, from their `.gpx` tracks. A drive without a good one gets it from the GPS logs still on the comma |
| `comma-sync map-regions` | The states and countries there are offline maps of, and which are here (JSON) |
| `comma-sync get-maps <region...>` | Download their maps, from [VersaTiles](https://versatiles.org). `usa` stands for all its states, `world` for everything. A stopped download goes on where it was. `updates` stands for every map here that there is a newer one of |
| `comma-sync map-updates` | Ask whether there are newer maps than the ones here. `map-regions` then says `"old": true` for those |
| `comma-sync drop-maps <region...>` | Remove them |
| `comma-sync tripmap <drive folder>` | Draw a drive's map from its `.gpx` track, and print where it is (JSON) |
| `comma-sync viewer` | What the apps show a drive with: its videos and its map. Prints an address that only works on this computer and is new every time; add `?drive=<drive folder>`. It runs until it is stopped |
| `comma-sync pictures <folder> <route>=<name>…` | Save a small still of drives that are still on the comma, as `<name>.jpg` |
| `comma-sync space <folder…>` | Room left on the drives those folders are on (JSON) |
| `comma-sync video-format` | Whether this computer makes H.264 or H.265 faster, in seconds for a short test |
| `comma-sync gpu` | Which graphics card or processor makes the extra videos, and why (`--json`: list the NVIDIA cards) |
| `comma-sync ssh-key` | This computer's public SSH key, for GitHub. `--create` makes one if there is none, as `ssh-keygen -t ed25519` does, and never writes over what is there |
| `comma-sync update-check` | Check GitHub for a newer release |
| `comma-sync version` | Print the core version |

The apps bring the program along:

- **macOS:** `"/Applications/Comma Sync.app/Contents/MacOS/comma-sync"`
- **Windows:** `& "$env:LOCALAPPDATA\Comma Sync\comma-sync.exe"` (in PowerShell)
- **Linux:** `comma-sync`, with the `.deb` or `.rpm`

Add `--json` to `sync`/`batch`/`restitch` for a machine-readable progress stream.
`batch --skip-synced` passes over drives already synced (what **Download All** uses);
without it, `batch` makes what each drive it's given doesn't have yet. When an extra video is asked for and a drive's
individual videos are complete, those are used and nothing is downloaded. `batch` keeps the order the drives are given
in, for both the downloads and the renders.

Only one run works on a footage folder at a time: a second `sync`/`batch`/`download`/`restitch`
pointed at the same folders exits with code **3** and says so (the lock is a
`.comma-sync.lock` file in the footage and chunks folders, released automatically when the run
ends). Stopping a run (Ctrl-C, or SIGTERM) stops ffmpeg cleanly and keeps every finished file;
the next run picks up the rest.

## Settings

Settings are environment variables. You put them in front of the command, for example to look for
the comma at one address:

- **macOS and Linux:** `COMMA_IP=192.168.1.50 comma-sync discover`
- **Windows** (PowerShell): `$env:COMMA_IP = "192.168.1.50"`, and then the command on its own line

The apps have their own settings and don't need these.

**Where things go**

| Variable | Default | Purpose |
|----------|---------|---------|
| `ROOT` | `./Comma Footage` | Where stitched videos go |
| `CHUNKS_DIR` | `ROOT/Raw HEVC Chunks` | Where raw chunks are kept, and extra videos while they are made ("Temporary files" in the apps) |
| `EXTRAS_LOCAL` | _(auto)_ | Whether extra videos are made in `CHUNKS_DIR` and then copied to `ROOT`, instead of right in `ROOT`. By default when `ROOT` is on a network drive and `CHUNKS_DIR` isn't; `0` or `1` decides it |
| `EXTRAS_COPY_LIMIT` | _(none)_ | Cap the rate of each of those copies (`8m` = 8 MB/s), to leave some of the network to others |
| `CLEAN_RAW` | `0` | `1` = delete a drive's chunks once every requested output is verified |

**What gets made**

| Variable | Default | Purpose |
|----------|---------|---------|
| `CAMERAS` | `road,wide,driver` | Which cameras to download (fewer = faster transfers) |
| `WITH_AUDIO` | `1` | Mux mic audio when present (`0` = video only; also skips downloading the mic track) |
| `WITH_COMBINED` | `0` | `1` = also render the combined multi-angle video |
| `PRIMARY_CAM` / `SECONDARY_CAM` / `TERTIARY_CAM` | `road` / `wide` / `driver` | Combined-video slots (`road`\|`wide`\|`driver`, or `none` for the third) |
| `WITH_360` | `0` | `1` = also render the 360/180 video for VR headsets |
| `VR_VIEW` | `360` | What it shows: `360` (needs all three cameras), or half of that: `driver`, `wide`, or `wide-road` (the road camera laid over the wide one) |
| `VR_QUALITY` | `best` | `best`, `high`, `standard` (what 1.3.0 made) or `low` |
| `WITH_VERTICAL` | `0` | `1` = also render the vertical phone video (needs wide + driver) |
| `VERTICAL_DRIVER_POS` | `bottom` | Which pane the driver camera takes: `bottom`\|`top` |
| `VERTICAL_FEATHER` | `0` | Pixels to soften the road overlay's edge; `0` = hard edge |
| `EXTRAS_LAST` | `1` | Make every drive's individual videos first, then the extra ones; `0` = each drive's extras right after its own |
| `NVENC_GPU` | _(empty)_ | Which NVIDIA card makes the extra videos: its number or its `GPU-…` id, as `nvidia-smi -L` shows them. Empty = the driver's first choice. In the Windows and Linux app: **Settings → Outputs** |
| `HWENC` | _(empty)_ | `cpu` = make the extra videos on the processor; `nvenc` = try only an NVIDIA card; `vaapi` = use an Intel or AMD chip (Linux) |
| `EXTRAS_CODEC` | `h264` | What the extra videos are made in: `h264` plays on nearly everything; older devices may not play `h265`; `auto` (what the apps start with) is whichever this computer makes faster, measured once. A video that is already there isn't made again for it. In the apps: **Settings → Outputs** |
| `EXTRAS_PARALLEL` | `0` | `1` = render a drive's extra videos at the same time instead of one after another, the quickest first |
| `COUNT_MODE` | `trust` | `trust` = reuse frame counts taken during the download (spot-checked); `ffprobe` = always re-count |
| `WITH_TRIPS` | `0` | `1` = also download the comma's small GPS logs and save a trip map (`.pdf`) and the exact track (`.gpx`) next to each drive's videos |
| `MAP_STYLE` | `light` | `light`, `dark` or `both`: a dark map is saved as `__map_dark.pdf` |
| `MAP_STREETS` | `1` | `0` = draw the route without streets. `1` = take them from the offline maps, or from OpenFreeMap for a drive outside those |
| `COMMA_SYNC_MAPS_DIR` | see below | Where the offline maps are kept. Otherwise `~/Library/Application Support/comma-sync/maps` on a Mac, `~/.local/share/comma-sync/maps` on Linux, `%LOCALAPPDATA%\comma-sync\maps` on Windows |
| `STREAM_CONCAT` | `1` | `0` = join a camera's chunks into a temporary file before muxing, instead of letting ffmpeg read them where they are |

**Transfer & connection**

| Variable | Default | Purpose |
|----------|---------|---------|
| `SYNC_ORDER` | `all-first` | `all-first` downloads everything before stitching; `per-drive` stitches each drive as it lands |
| `SYNC_ORDER_BY` | `oldest` | Which new drive `sync` takes first: `oldest` or `newest` (renders follow the same order) |
| `AT_RISK_FIRST` | `1` | Take drives the comma is about to delete (it's nearly full) before everything else; `0` = plain order |
| `COMMA_IP` | _(empty)_ | Where to look for the comma first, for example `192.168.1.50`. If it isn't there, the search goes on as usual. In the apps: **Settings → Connection** |
| `REMOTE_PORT` | `22` | SSH port (older devices used `8022`) |
| `SSH_KEY` | `~/.ssh/id_ed25519` | Private key to authenticate with |
| `AUTO_DISCOVER` | `1` | `0` = skip the subnet scan (which can disturb weak WiFi); relies on mDNS or `COMMA_IP` |
| `SCAN_NEW_NETWORKS` | `0` | Once your comma has been found somewhere, only networks it has been found on are scanned. `1` = scan any network you're on (the apps' **Search This Network** button) |
| `USE_USB` / `USB_PORT` | `0` / `2222` | Transfer over a USB-C/ADB link instead of WiFi (enable ADB on the comma; not faster than WiFi) |
| `TRANSFER_CONNS` | `3` | Connections downloading a drive at once (1–4). Several streams hold up better on a busy WiFi network; always `1` with `BWLIMIT` |
| `HASH_DURING` | `1` | The comma checksums each file while the next downloads; `0` = checksum the whole drive after the last file |
| `BWLIMIT` | _(none)_ | Cap the transfer rate (e.g. `3m` = 3 MB/s) to lower the comma's power draw if it reboots mid-transfer |
| `SKIP_LATEST` / `MIN_AGE_SECS` | `1` / `120` | Skip a drive that's still being recorded until it's this many seconds old |
| `FPS` | `20` | Frame rate of the recorded chunks |
| `VERIFY_READBACK` | `1` | `0` = skip re-reading each downloaded file from the drive (the comma's checksums are still checked) |
| `STALL_SECS` | `20` | Seconds without data before a stuck connection is dropped and resumed |

## How downloads are checked

A file only counts as downloaded once it is proven identical to the comma's copy:

1. It's written under a temporary `.part` name, flushed to the drive, and only then renamed, so a
   file with its final name is always complete.
2. Its SHA-256 (and its frame count) is computed in the same pass that writes it.
3. It's read back from the drive with the cache bypassed, proving what the drive actually holds.
4. When the drive's files are all in, the comma is asked for their SHA-256s in one low-priority
   command (about 30 seconds for a 30-minute drive), and every file must match. A mismatch is
   fetched again; a second mismatch is reported as an error and the drive isn't marked done.
5. What was proven is recorded next to the chunks (`.csync.json`), so later runs don't re-check
   it — unless the file has changed since.

If the WiFi link goes quiet for 20 seconds the connection is dropped and re-opened, and the
partial file resumes with its last 4 MiB fetched again. Chunks downloaded by older versions are
checked against the comma the next time it's reachable.

## How the videos are made

- The comma records one-minute pieces of raw video per camera, in `/data/media/0/realdata/`.
  They're joined into one MP4 per camera without re-encoding, so nothing is lost. The cameras are
  done at the same time when everything is on one disk, and one after another otherwise.
- The comma's microphone starts a few seconds after its cameras. That gap is measured for every
  drive and put back, which keeps sound and picture together.
- In the 360°, 180° wide + road and vertical videos the road camera is laid over the wide one,
  lined up from that drive's own footage.
- The 360° file (`__vr360.mp4`) carries the data that headsets and YouTube look for. The 180° ones
  (`__driver_180.mp4`, `__wide_180.mp4`, `__wide_road_180.mp4`) say that they are the front half
  of a sphere, and end in `_180` for players that go by the name. Each view is its own file.
- `best` and `high` are H.265, made by the graphics chip where it can (Macs, NVIDIA cards) and by
  the processor (libx265) otherwise. `standard` and `low` are H.264, which nearly everything
  plays, unless the extra videos are made in H.265 (**Settings → Outputs**). The sizes stay within
  [what Meta's headsets can decode](https://developers.meta.com/horizon/documentation/android-apps/media-requirements/).
- Re-stitching a drive makes its 360/180 video again when the quality you chose is higher than
  the one it has. A better one that's already there is kept.
- Extra videos are made one at a time, on the graphics chip where there is one: the quickest of
  every drive first, the longest last.
- Raw recordings are only deleted (if you turned that on) once every video you asked for is
  there and plays.

The first version of Comma Sync was a shell script, [`comma-sync.sh`](../comma-sync.sh). It's
retired, but still here for anyone who wants it.
