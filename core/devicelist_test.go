package main

import (
	"reflect"
	"testing"
)

// The fast listing must report exactly what the original per-file loop did: segment
// count, du-style size, sorted camera names, and the earliest .hevc time within a day of
// the newest — so a first segment written before the clock synced can't date the drive.
func TestParseFastListing(t *testing.T) {
	out := `bash: warning: setlocale: LC_ALL: cannot change locale
#FAST1
d|0000004a--abc--0|1760000000.0000000000|96|4
f|0000004a--abc--0/fcamera.hevc|1742800000.5000000000|9000|12
f|0000004a--abc--0/qcamera.ts|1742800000.0000000000|40000|40
d|0000004a--abc--1|1760000060.0000000000|96|4
f|0000004a--abc--1/fcamera.hevc|1760000060.0000000000|9000|12
f|0000004a--abc--1/ecamera.hevc|1760000061.0000000000|9000|12
f|0000004a--abc--1/qcamera.ts|1760000060.0000000000|900|4
d|boot--0|1760000000.0|96|4
f|boot--0/log|1760000000.0|10|4
d|foo--bar|1760000000.0|96|4
f|stray.txt|1760000000.0|10|4`
	mode, lines := splitListing(out)
	if mode != "#FAST1" {
		t.Fatalf("marker not found past the shell warning: %q", mode)
	}
	routes := parseFastListing(lines)
	got := fastListings(routes)
	want := []devListing{{
		route: "0000004a--abc",
		mt:    1760000060, // the March segment is >1 day older than the newest, so skipped
		cams:  []string{"ecamera.hevc", "fcamera.hevc"},
		cnt:   2,
		kb:    4 + 12 + 40 + 4 + 12 + 12 + 4,
		// What a download of only some cameras would move (T7).
		camKB: map[string]int64{"road": 24, "wide": 12, "audio": 44},
		// The newest camera file, for the "still recording?" check without asking again.
		newest: 1760000061,
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("listing\n got %+v\nwant %+v", got, want)
	}
	// Audio is judged from the newest qcamera.ts big enough to read — segment 1's is a stub.
	q := routes["0000004a--abc"].qcams
	if q[0].size < qcamHeadBytes || q[1].size >= qcamHeadBytes {
		t.Fatalf("qcamera sizes not recorded: %+v", q)
	}
}

func TestLegacyListingStillParsed(t *testing.T) {
	mode, lines := splitListing("#LEGACY1\n0000004a--abc|1760000060|ecamera.hevc,fcamera.hevc|2|88\n")
	got := parseLegacyListing(lines)
	if mode != "#LEGACY1" || len(got) != 1 || got[0].cnt != 2 || got[0].kb != 88 || got[0].mt != 1760000060 {
		t.Fatalf("legacy listing misread: %q %+v", mode, got)
	}
}
