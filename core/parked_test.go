package main

import (
	"os/exec"
	"slices"
	"testing"
	"time"
)

// The connections of one drive are used again for the next, and closed after the last.
func TestConnectionsAreKeptBetweenDrives(t *testing.T) {
	fc := newFakeComma(t, testRoute)
	t.Cleanup(closeParked)
	h, p := fc.hostPort()
	get := func(first int) {
		t.Helper()
		for seg := first; seg < first+4; seg++ {
			fc.addFile(seg, "fcamera.hevc", randBytes(2_000_000), time.Hour)
		}
		if on, err := fetchFromComma(testRoute, h, p); !on || err != nil {
			t.Fatal(on, err)
		}
		fc.assertSame(t)
	}
	keepConns(true)
	get(0)
	n := fc.logins.Load()
	if n < 2 || len(parked.idle) != int(n) {
		t.Fatalf("%d logins, %d kept", n, len(parked.idle))
	}
	// One of them has died meanwhile: it isn't used, and nothing fails.
	parked.idle[len(parked.idle)-1].Close()
	keepConns(false)
	get(4)
	if more := fc.logins.Load() - n; more > 1 {
		t.Errorf("logged in %d more times for the second drive", more)
	}
	closeParked()
	if len(parked.idle) != 0 {
		t.Errorf("%d connections left", len(parked.idle))
	}
}

func TestExtrasInH265(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	for v, want := range map[string]bool{"": false, "h264": false, "h265": true, "HEVC": true, "x": false} {
		t.Setenv("EXTRAS_CODEC", v)
		_, _, _, enc := extraEncoder(320, 240)("[0:v]null[v]", "2M", "28")
		if got := slices.Contains(enc, "hvc1"); got != want {
			t.Errorf("%q: %v", v, enc)
		}
	}
	// Switched in the middle of a run: only said, nothing that is being made is given up for it.
	clearLive(t, "WITH_VERTICAL=1", "EXTRAS_CODEC=h264")
	before := currentPlan(liveEnv)
	setLive([]byte(`{"EXTRAS_CODEC":"h265"}`))
	after := currentPlan(liveEnv)
	if said := after.changesFrom(before); len(said) != 1 || !after.wants(before.extras[0].spec) {
		t.Errorf("%q", said)
	}
}
