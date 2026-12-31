// comma-sync core — a single cross-platform binary backing the front-ends.
// The bash script and macOS app are unaffected; this is built alongside them.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"syscall"
)

func usage() {
	fmt.Fprintln(os.Stderr, `comma-sync (core)

Usage:
  comma-sync discover               Find the comma, print its IP (JSON)
  comma-sync maps <route>...         Make the trip maps of finished drives again, from their GPS tracks
  comma-sync map-regions             The states and countries there are maps of, and which are here (JSON)
  comma-sync map-updates             Ask whether there are newer maps than the ones here
  comma-sync get-maps <region>...    Download their maps, so that trip maps need no internet
                                     ("updates": all that there is a newer map of)
  comma-sync drop-maps <region>...   Remove them
  comma-sync gpu [--json]           Report which video encoder will be used, and why (JSON: the NVIDIA cards)
  comma-sync list [--json]          List drives on this computer + still on the comma
  comma-sync sync [--json]          Download new drives and stitch them
  comma-sync restitch <route> [--json]   Make the videos one drive lacks (re-downloads if needed)
  comma-sync download <route> [--json]   Download one drive's chunks only (no stitch)
  comma-sync batch <route...> [--json]   Process several drives (all transfers, then stitches)
  comma-sync space <folder...>      Room left on the drives these folders are on (JSON)
  comma-sync pictures <folder> <route>=<name>  Save a small still of a drive that is still on the comma
  comma-sync tripmap <drive folder> Draw a drive's map from its GPS track, print where it is (JSON)
  comma-sync viewer                 Show drives: videos and map, at an address on this computer only
  comma-sync ssh-key [--create]     This computer's public SSH key, for GitHub; --create makes one if there is none
  comma-sync update-check [--json]  Check GitHub for a newer release
  comma-sync version

Env: ROOT, CHUNKS_DIR, COMMA_IP, REMOTE_PORT, SSH_KEY, WITH_AUDIO,
     CLEAN_RAW, SKIP_LATEST, MIN_AGE_SECS, FPS, USE_USB, USB_PORT,
     SYNC_ORDER, EXTRAS_LAST, WITH_COMBINED, WITH_360, VR_VIEW,
     VR_QUALITY, WITH_VERTICAL, WITH_TRIPS, MAP_STREETS, MAP_STYLE,
     NVENC_GPU`)
}

func fail(err error) {
	flushEvents() // don't exit on top of queued output
	fmt.Fprintln(os.Stderr, "!! "+err.Error())
	removeTempDir()
	stopWork()
	if errors.Is(err, errBusy) {
		os.Exit(exitBusy)
	}
	os.Exit(1)
}

// skipSynced (--skip-synced) makes `batch` pass over drives already recorded as synced,
// so "Download All" doesn't even look at finished work. Without it a batch goes through each drive
// it is given and makes what isn't there yet, which is what Re-stitch means.
var skipSynced bool

// prepareWork runs before any command that downloads or stitches: it refuses to start
// on a footage drive that isn't connected, takes the folder lock so a second run can't
// trample this one, and arranges a tidy stop when the app presses Stop.
func prepareWork() {
	for _, d := range []string{chunksDir(), rootDir()} {
		if v := missingVolume(d); v != "" {
			fail(fmt.Errorf("the drive \"%s\" isn't connected — plug it in and try again (%s)", v, d))
		}
	}
	if err := lockFolders(); err != nil {
		fail(err)
	}
	clearWork() // from a run that was killed
	handleStop()
	// A download makes a lot of short-lived memory. Clearing it up less often takes a third off
	// the processor's work, for about 10 MB more memory.
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(400)
	}
}

// stopping: a stop was asked for, and this process is about to end.
var stopping atomic.Bool

// orEnd doesn't come back once a stop was asked for. A video whose ffmpeg was ended for that hasn't
// failed, and the next one isn't begun: handleStop ends the process in a moment.
func orEnd() {
	if stopping.Load() {
		select {}
	}
}

// handleStop: on SIGTERM/SIGINT (the app's Stop button, Ctrl-C) stop what we started,
// write out the last events and leave. Finished files are always safe — every download
// and render is written to a .part and renamed only when complete — so stopping costs
// only the file in progress, which the next run resumes or redoes.
func handleStop() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGTERM, os.Interrupt)
	stopOnClose, liveSettings := os.Getenv("STOP_ON_STDIN_CLOSE") == "1", os.Getenv("LIVE_SETTINGS") == "1"
	if stopOnClose || liveSettings {
		go func() {
			if liveSettings {
				readLiveSettings(os.Stdin)
			} else {
				_, _ = io.Copy(io.Discard, os.Stdin)
			}
			// The Linux and Windows app asks for a stop by closing our standard input: Windows
			// has no SIGTERM, and this way a run also ends cleanly if the app itself goes away.
			if stopOnClose {
				ch <- syscall.SIGTERM
			}
		}()
	}
	go func() {
		<-ch
		stopping.Store(true)
		stopChildren()
		stopWork()
		stopChildren() // one that was begun in that very moment
		emit(ProgressEvent{Type: "log", Message: "==> Stopped. Finished files are kept; the next run picks up the rest."})
		flushEvents()
		removeTempDir()
		os.Exit(130)
	}()
}

// streamList (--stream, with --json) makes `list` report in two phases. The plain form
// still prints a single array, which the Linux/Windows app relies on.
var streamList bool

func main() {
	// Events are written by a background goroutine, so the last of them have to be
	// drained before the process goes away.
	defer flushEvents()
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	// shared flag parsing
	var positional []string
	for _, a := range os.Args[2:] {
		switch {
		case a == "--json":
			jsonProgress = true
		case a == "--stream":
			streamList = true
		case a == "--skip-synced":
			skipSynced = true
		case strings.HasPrefix(a, "-"):
			// ignore unknown flags for now
		default:
			positional = append(positional, a)
		}
	}

	// The query commands answer with ONE document on stdout, so nothing else may be
	// written there; events raised while they work go to stderr.
	switch os.Args[1] {
	case "list", "discover", "space", "tripmap", "pictures", "update-check", "map-regions", "map-updates", "ssh-key":
		eventsToStderr = true
	case "sync", "batch", "download", "restitch", "maps":
		prepareWork()
		defer removeTempDir()
		defer stopWork()
	}

	switch os.Args[1] {
	case "discover":
		host, _, cleanup, err := target()
		if err != nil {
			fail(err)
		}
		cleanup()
		transport := "wifi"
		if useUSB() {
			transport = "usb"
		}
		out, _ := json.Marshal(map[string]string{"ip": host, "transport": transport})
		fmt.Println(string(out))

	case "list":
		if jsonProgress && streamList {
			// Two snapshots, one JSON object per line: everything on this Mac as soon as
			// the disk scan finishes, then the full list once the comma has answered. Lines
			// saying how far it is come in between (scanprogress.go).
			scanOut = func(line []byte) { fmt.Println(string(line)) }
			printSnapshot := func(phase string, d []Drive) {
				if d == nil {
					d = []Drive{}
				}
				var st *commaStorage
				if phase == "final" {
					st = lastStorage // how full the comma is, when it answered
				}
				writeScanLine(struct {
					Phase  string        `json:"phase"`
					Drives []Drive       `json:"drives"`
					Comma  *commaStorage `json:"comma,omitempty"`
				}{phase, d, st})
			}
			printSnapshot("final", listDrivesPhased(func(local []Drive) { printSnapshot("local", local) }))
			break
		}
		drives := listDrives()
		if jsonProgress {
			out, _ := json.Marshal(drives)
			fmt.Println(string(out))
		} else {
			for _, d := range drives {
				fmt.Printf("%s\t%s\t%s\t%d KB\t%d min\t[%s]\n",
					d.Route, d.Stamp, joinCams(d.Cameras), d.SizeKB, d.Segments, d.Location)
			}
		}

	case "sync":
		if err := cmdSync(); err != nil {
			fail(err)
		}

	case "restitch":
		if len(positional) == 0 {
			fmt.Fprintln(os.Stderr, "usage: comma-sync restitch <route>")
			os.Exit(2)
		}
		if err := cmdRestitch(positional[0]); err != nil {
			fail(err)
		}

	case "download":
		if len(positional) == 0 {
			fmt.Fprintln(os.Stderr, "usage: comma-sync download <route>")
			os.Exit(2)
		}
		if err := cmdDownload(positional[0]); err != nil {
			fail(err)
		}

	case "batch":
		if len(positional) == 0 {
			fmt.Fprintln(os.Stderr, "usage: comma-sync batch <route> [route...]")
			os.Exit(2)
		}
		if err := cmdBatch(positional); err != nil {
			fail(err)
		}

	case "maps":
		if len(positional) == 0 {
			fmt.Fprintln(os.Stderr, "usage: comma-sync maps <route> [route...]")
			os.Exit(2)
		}
		if err := cmdMaps(positional); err != nil {
			fail(err)
		}

	case "map-regions":
		cmdMapRegions()

	case "map-updates":
		if err := cmdMapUpdates(); err != nil {
			fail(err)
		}

	case "get-maps", "drop-maps":
		if len(positional) == 0 {
			fmt.Fprintln(os.Stderr, "usage: comma-sync "+os.Args[1]+" <region> [region...]")
			os.Exit(2)
		}
		run := cmdDropMaps
		if os.Args[1] == "get-maps" {
			run = cmdGetMaps
			handleStop()
		}
		if err := run(positional); err != nil {
			fail(err)
		}

	case "space":
		type room struct {
			Free  int64 `json:"free"`
			Total int64 `json:"total"`
		}
		rooms := make([]*room, len(positional)) // null = can't be told
		for i, dir := range positional {
			if free, total, ok := diskSpace(dir); ok {
				rooms[i] = &room{free, total}
			}
		}
		out, _ := json.Marshal(rooms)
		fmt.Println(string(out))

	case "tripmap":
		if len(positional) == 0 {
			fmt.Fprintln(os.Stderr, "usage: comma-sync tripmap <drive folder>")
			os.Exit(2)
		}
		if err := cmdTripMap(positional[0]); err != nil {
			fail(err)
		}

	case "viewer":
		handleStop()
		if err := cmdViewer(); err != nil {
			fail(err)
		}

	case "pictures":
		if len(positional) < 2 {
			fmt.Fprintln(os.Stderr, "usage: comma-sync pictures <folder> <route>=<name> [...]")
			os.Exit(2)
		}
		if err := cmdPictures(positional[0], positional[1:]); err != nil {
			fail(err)
		}

	case "gpu":
		if jsonProgress {
			printNvidiaCards()
		} else {
			reportGPU()
		}

	case "video-format":
		cmdVideoFormat()

	case "ssh-key":
		if err := cmdSSHKey(os.Args[2:]); err != nil {
			fail(err)
		}

	case "update-check":
		cmdUpdateCheck(os.Args[2:])

	case "update-support":
		cmdUpdateSupport(parseUpdateArgs(os.Args[2:]))

	case "update-install", "update-apply", "update-finish":
		run := map[string]func(updateArgs) error{"update-install": cmdUpdateInstall, "update-apply": cmdUpdateApply, "update-finish": cmdUpdateFinish}
		if err := run[os.Args[1]](parseUpdateArgs(os.Args[2:])); err != nil {
			fail(err)
		}

	case "version":
		fmt.Println("comma-sync core " + coreVersion)

	default:
		usage()
		os.Exit(2)
	}
}
