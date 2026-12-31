package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const remoteUser = "comma"
const remotePath = "/data/media/0/realdata/"

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func rootDir() string { return envOr("ROOT", "Comma Footage") }
func chunksDir() string {
	if v := os.Getenv("CHUNKS_DIR"); v != "" {
		return v
	}
	return filepath.Join(rootDir(), "Raw HEVC Chunks")
}
func ipCachePath() string { return filepath.Join(rootDir(), ".last_ip") }
func ledgerPath() string  { return filepath.Join(rootDir(), ".processed_routes") }
func withAudio() bool     { return envOr("WITH_AUDIO", "1") != "0" }

// Combined multi-angle video: roles by label (road|wide|driver).
func withCombined() bool   { return os.Getenv("WITH_COMBINED") == "1" }
func primaryCam() string   { return envOr("PRIMARY_CAM", "road") }
func secondaryCam() string { return envOr("SECONDARY_CAM", "wide") }
func tertiaryCam() string  { return envOr("TERTIARY_CAM", "driver") }

// The 360/180 video for VR headsets. VR_VIEW chooses what is in it (vrViews): 360 (all three
// cameras, the default), driver, wide or wide-road. VR_QUALITY chooses how good it is
// (vrQualities): best (the default), high, standard or low.
func with360() bool { return os.Getenv("WITH_360") == "1" }
func vrChoice() (vrView, vrQuality) {
	return vrViewFor(os.Getenv("VR_VIEW")), vrQualityFor(os.Getenv("VR_QUALITY"))
}

// Sync order: "all-first" (default) downloads every new drive before any stitching
// starts — the transfer finishes as fast as possible while the comma is reachable,
// then rendering happens afterwards. "per-drive" stitches each drive right after it
// downloads (the old behavior).
func syncAllFirst() bool { return envOr("SYNC_ORDER", "all-first") != "per-drive" }

// extrasLast (default on; EXTRAS_LAST=0 turns it off) leaves the extra videos until every
// drive's individual ones are done, so all of those can be watched sooner. Off, each drive's
// extras are made right after its own videos.
func extrasLast() bool { return os.Getenv("EXTRAS_LAST") != "0" }

// Vertical phone-format video: wide + driver stacked portrait, road overlaid sharp on
// the wide. VERTICAL_DRIVER_POS chooses which pane the driver cam takes (bottom|top).
func withVertical() bool { return os.Getenv("WITH_VERTICAL") == "1" }

// roadFeather is how many pixels the road overlay fades out over at its edges.
//
// DEFAULT 0 = hard edge, the original behavior. Any blend makes both cameras partly
// visible inside the band, and since a nearby object sits at a different place in each
// one, it can appear twice there. Blending is therefore opt-in via VERTICAL_FEATHER
// rather than something applied to everyone's footage by default.
func roadFeather() int {
	n := 0
	if v, err := strconv.Atoi(os.Getenv("VERTICAL_FEATHER")); err == nil && v >= 0 {
		n = v
	}
	if n > 40 {
		n = 40
	}
	return n
}
func verticalDriverPos() string {
	if os.Getenv("VERTICAL_DRIVER_POS") == "top" {
		return "top"
	}
	return "bottom"
}

func commaPort() int {
	if n, err := strconv.Atoi(os.Getenv("REMOTE_PORT")); err == nil && n > 0 {
		return n
	}
	return 22
}

// allCameras are the comma's camera files, in the order they are listed everywhere.
var allCameras = []string{"fcamera.hevc", "ecamera.hevc", "dcamera.hevc"}

// camFile maps a friendly label to its camera file ("" if unknown).
func camFile(label string) string {
	for _, c := range allCameras {
		if labelFor(c) == label {
			return c
		}
	}
	return ""
}

// wantCameras is the set of camera files to download, from CAMERAS (labels, comma-
// separated; default "road,wide,driver"). Fewer cameras is the one thing that makes a
// transfer faster — the comma's radio is the limit — at the cost of those angles never
// being saved. An unreadable or empty setting means all three, never none.
func wantCameras() map[string]bool {
	set := map[string]bool{}
	for _, l := range strings.Split(envOr("CAMERAS", "road,wide,driver"), ",") {
		if c := camFile(strings.TrimSpace(strings.ToLower(l))); c != "" {
			set[c] = true
		}
	}
	if len(set) == 0 {
		for _, c := range allCameras {
			set[c] = true
		}
	}
	return set
}

// wantedLabels is wantCameras as sorted labels ("road,wide"), for the ledger and logs.
func wantedLabels() []string {
	w := wantCameras()
	var out []string
	for _, c := range allCameras {
		if w[c] {
			out = append(out, labelFor(c))
		}
	}
	return out
}

// label maps a camera filename to a friendly name (mirrors comma-sync.sh).
func labelFor(cam string) string {
	switch cam {
	case "fcamera.hevc":
		return "road"
	case "ecamera.hevc":
		return "wide"
	case "dcamera.hevc":
		return "driver"
	default:
		return strings.TrimSuffix(cam, ".hevc")
	}
}

func joinCams(c []string) string { return strings.Join(c, ",") }

func cleanRaw() bool   { return os.Getenv("CLEAN_RAW") == "1" }
func skipLatest() bool { return envOr("SKIP_LATEST", "1") != "0" }
func useUSB() bool     { return os.Getenv("USE_USB") == "1" }
func fps() string      { return envOr("FPS", "20") }

// bwLimitBytesPerSec parses BWLIMIT ("3m" = 3 MB/s, "500k", bare = KB/s) to bytes/sec;
// 0 = unlimited. Throttling lowers the comma's power draw on weak supplies.
func bwLimitBytesPerSec() int64 { return rateOf("BWLIMIT") }

func rateOf(key string) int64 {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	if v == "" {
		return 0
	}
	mult := int64(1024) // bare number = KB/s (rsync convention)
	switch {
	case strings.HasSuffix(v, "m"):
		mult, v = 1024*1024, strings.TrimSuffix(v, "m")
	case strings.HasSuffix(v, "k"):
		mult, v = 1024, strings.TrimSuffix(v, "k")
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || f <= 0 {
		return 0
	}
	return int64(f * float64(mult))
}

func minAgeSecs() int64 {
	if n, err := strconv.ParseInt(envOr("MIN_AGE_SECS", "120"), 10, 64); err == nil {
		return n
	}
	return 120
}

func usbPort() int {
	if n, err := strconv.Atoi(envOr("USB_PORT", "2222")); err == nil && n > 0 {
		return n
	}
	return 2222
}
