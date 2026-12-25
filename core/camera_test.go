package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWantFileFollowsCameras(t *testing.T) {
	t.Setenv("CAMERAS", "road, Wide")
	t.Setenv("WITH_AUDIO", "1")
	for name, want := range map[string]bool{"fcamera.hevc": true, "ecamera.hevc": true, "dcamera.hevc": false, "qcamera.ts": true, "rlog.zst": false} {
		if wantFile(name) != want {
			t.Errorf("wantFile(%s) = %v", name, !want)
		}
	}
	t.Setenv("WITH_AUDIO", "0")
	if wantFile("qcamera.ts") {
		t.Error("qcamera.ts wanted with audio off")
	}
	t.Setenv("CAMERAS", "nonsense")
	if len(wantCameras()) != 3 {
		t.Error("an unreadable CAMERAS must mean all three, never none")
	}
}

func TestLedgerCameraSets(t *testing.T) {
	t.Setenv("ROOT", t.TempDir())
	os.WriteFile(ledgerPath(), []byte("oldroute\n"), 0o644) // written by an older version: all three
	t.Setenv("CAMERAS", "road,wide,driver")
	if !ledgerHas("oldroute") {
		t.Fatal("a bare ledger line must cover all three cameras")
	}
	t.Setenv("CAMERAS", "road,wide")
	ledgerAdd("r1")
	if !ledgerHas("r1") {
		t.Fatal("r1 not recorded")
	}
	b, _ := os.ReadFile(ledgerPath())
	if string(b) != "oldroute\nr1 cameras=road,wide\n" {
		t.Fatalf("ledger = %q", b)
	}
	t.Setenv("CAMERAS", "road,wide,driver")
	if ledgerHas("r1") {
		t.Fatal("enabling the driver camera must make r1 unprocessed again")
	}
	ledgerAdd("r1")
	if !ledgerHas("r1") {
		t.Fatal("after processing with all three, r1 is done")
	}
	t.Setenv("CAMERAS", "driver")
	if !ledgerHas("r1") {
		t.Fatal("a subset of what was processed is covered")
	}
}

func TestCompletenessUsesExpectedCameras(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CHUNKS_DIR", dir)
	mk := func(seg, name string) {
		os.MkdirAll(filepath.Join(dir, seg), 0o755)
		os.WriteFile(filepath.Join(dir, seg, name), []byte("x"), 0o644)
	}
	// Both segments hold the same two cameras, so the old rule calls it complete…
	for _, s := range []string{"r--0", "r--1"} {
		mk(s, "fcamera.hevc")
		mk(s, "ecamera.hevc")
	}
	if !localRouteLooksComplete("r") {
		t.Fatal("legacy rule: same cameras in every segment is complete")
	}
	// …but the comma had the driver camera too, and it never arrived.
	for _, s := range []string{"r--0", "r--1"} {
		updateSidecar(filepath.Join(dir, s), func(sc *sidecarFile) {
			sc.Expected = []string{"dcamera.hevc", "ecamera.hevc", "fcamera.hevc"}
		})
	}
	if localRouteLooksComplete("r") {
		t.Fatal("a camera the comma had is missing: not complete")
	}
	// A camera the comma never recorded is not missing.
	for _, s := range []string{"r--0", "r--1"} {
		updateSidecar(filepath.Join(dir, s), func(sc *sidecarFile) {
			sc.Expected = []string{"ecamera.hevc", "fcamera.hevc"}
		})
	}
	if !localRouteLooksComplete("r") {
		t.Fatal("every expected camera is here: complete")
	}
}

func TestTransferConnsDefaultsAndPowerLimit(t *testing.T) {
	t.Setenv("BWLIMIT", "")
	t.Setenv("TRANSFER_CONNS", "")
	if transferConns() != 3 {
		t.Fatalf("default = %d, want 3", transferConns())
	}
	t.Setenv("TRANSFER_CONNS", "9")
	if transferConns() != 4 {
		t.Fatal("capped at 4")
	}
	t.Setenv("BWLIMIT", "3m") // the weak-power cap applies per connection: never multiply it
	if transferConns() != 1 {
		t.Fatal("with BWLIMIT there must be one connection")
	}
}
