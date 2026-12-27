package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A second run on the same folders is refused, with the reason, while the first holds it.
func TestSecondRunIsRefused(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ROOT", root)
	t.Setenv("CHUNKS_DIR", filepath.Join(root, "Raw HEVC Chunks"))
	if err := lockFolders(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, f := range heldLocks {
			f.Close()
		}
		heldLocks = nil
	}()
	// flock locks belong to the open file, so a second open in this same process stands in
	// for another app's run.
	f, _ := os.OpenFile(filepath.Join(root, lockName), os.O_RDWR, 0)
	defer f.Close()
	if err := tryLock(f); !errors.Is(err, errBusy) {
		t.Fatalf("second lock: %v, want errBusy", err)
	}
	saved := heldLocks
	heldLocks = nil
	err := lockFolders()
	heldLocks = saved
	if !errors.Is(err, errBusy) || !strings.Contains(err.Error(), fmt.Sprint(os.Getpid())) {
		t.Fatalf("lockFolders while held: %v", err)
	}
}

// Scratch of a run that died is removed; a live run's is not, however old.
func TestSweepKeepsLiveRunsScratch(t *testing.T) {
	tmp := t.TempDir()
	for _, v := range []string{"TMPDIR", "TMP", "TEMP"} { // the last two on Windows
		t.Setenv(v, tmp)
	}
	// A process that has certainly exited.
	cmd := exec.Command(os.Args[0], "-test.list", "^$")
	must(t, cmd.Run())
	dead := filepath.Join(tmp, fmt.Sprintf("%s%d-x", runTempPrefix, cmd.Process.Pid))
	live := filepath.Join(tmp, fmt.Sprintf("%s%d-y", runTempPrefix, os.Getppid()))
	os.MkdirAll(dead, 0o755)
	os.MkdirAll(live, 0o755)
	sweepStaleTemps()
	if _, err := os.Stat(dead); err == nil {
		t.Fatal("a dead run's scratch was kept")
	}
	if _, err := os.Stat(live); err != nil {
		t.Fatal("a live run's scratch was removed")
	}
}

func TestMissingVolume(t *testing.T) {
	gone, name := "/Volumes/surely-not-a-drive-xyz/Comma Footage", "surely-not-a-drive-xyz"
	if runtime.GOOS == "windows" {
		for name = range strings.SplitSeq("Q: R: V: W: Y:", " ") {
			if _, err := os.Stat(name + `\`); err != nil {
				break
			}
		}
		gone = name + `\Comma Footage`
	}
	if missingVolume(gone) != name {
		t.Fatal("an unplugged drive wasn't noticed")
	}
	if missingVolume(t.TempDir()) != "" {
		t.Fatal("a folder on the startup disk was called a missing drive")
	}
}

func TestEnoughSpace(t *testing.T) {
	if err := enoughSpace(t.TempDir(), 1<<20, "to test"); err != nil {
		t.Fatalf("1 MB should fit: %v", err)
	}
	if err := enoughSpace(t.TempDir(), 1<<60, "to test"); !errors.Is(err, errNoSpace) {
		t.Fatalf("an exabyte fit: %v", err)
	}
}

func TestParseStorageAndDeleteSoon(t *testing.T) {
	// 20 GB free of 400 GB, 4 KB blocks: reserve is 10% = 40 GB, so it is already deleting.
	st := parseStorage("junk\n#DF 5242880 104857600 4096\n#FAST1\n")
	if st == nil || st.FreeKB != 20<<20 || st.TotalKB != 400<<20 || st.ReserveKB != 40<<20 {
		t.Fatalf("storage: %+v", st)
	}
	ls := []devListing{{route: "a", kb: 1 << 20, cnt: 10}, {route: "b", kb: 1 << 20, cnt: 10}}
	ds := []Drive{
		{Route: "new", Stamp: "2026-12-02_10-00-00", SizeKB: 30 << 20},
		{Route: "old", Stamp: "2026-11-01_10-00-00", SizeKB: 30 << 20},
	}
	markDeleteSoon(st, ls, ds)
	if !ds[1].DeleteSoon {
		t.Fatal("the oldest drive wasn't marked")
	}
	if ds[0].DeleteSoon {
		t.Fatal("the newer drive was marked though the oldest covers the shortfall")
	}
	plenty := &commaStorage{FreeKB: 300 << 20, TotalKB: 400 << 20, ReserveKB: 40 << 20}
	ds[1].DeleteSoon = false
	markDeleteSoon(plenty, ls, ds)
	if ds[0].DeleteSoon || ds[1].DeleteSoon {
		t.Fatal("drives marked with plenty of room")
	}
}

func TestOrderDrives(t *testing.T) {
	mk := func() []Drive {
		return []Drive{{Route: "b", Stamp: "2"}, {Route: "c", Stamp: "3"}, {Route: "a", Stamp: "1", DeleteSoon: true}}
	}
	ds := mk()
	t.Setenv("SYNC_ORDER_BY", "newest")
	orderDrives(ds)
	if ds[0].Route != "a" || ds[1].Route != "c" || ds[2].Route != "b" {
		t.Fatalf("newest first with at-risk ahead: %v %v %v", ds[0].Route, ds[1].Route, ds[2].Route)
	}
	t.Setenv("AT_RISK_FIRST", "0")
	ds = mk()
	orderDrives(ds)
	if ds[0].Route != "c" {
		t.Fatalf("newest first, at-risk off: %v", ds[0].Route)
	}
	t.Setenv("SYNC_ORDER_BY", "")
	ds = mk()
	orderDrives(ds)
	if ds[0].Route != "a" || ds[2].Route != "c" {
		t.Fatalf("oldest first: %v", ds)
	}
}

// Download All passes --skip-synced: a drive already in the ledger is passed over rather
// than re-rendered.
func TestBatchSkipSynced(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ROOT", root)
	t.Setenv("CHUNKS_DIR", filepath.Join(root, "c"))
	t.Setenv("USE_USB", "1")
	t.Setenv("PATH", t.TempDir()) // no adb: the comma is unreachable, which is fine here
	ledgerAdd("donedrive")
	var buf strings.Builder
	writeMu.Lock()
	eventOverride, jsonProgress = &buf, true
	writeMu.Unlock()
	defer func() {
		writeMu.Lock()
		eventOverride, jsonProgress = nil, false
		writeMu.Unlock()
	}()
	skipSynced = true
	defer func() { skipSynced = false }()
	if err := cmdBatch([]string{"donedrive"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		writeMu.Lock()
		out := buf.String()
		writeMu.Unlock()
		if strings.Contains(out, "Nothing to do") {
			if !strings.Contains(out, "already synced") || strings.Contains(out, "Phase 1") {
				t.Fatalf("unexpected run: %s", out)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the batch didn't report skipping the synced drive")
}

// A device row takes the pinned stamp (its output folder's name), so a drive stitched
// under it is recognised as synced even when the comma now reports a slightly later time.
func TestDeviceRowUsesPinnedStamp(t *testing.T) {
	dev := []Drive{
		{Route: "0000beef--cafe000001", Stamp: "2026-01-02_10-25-00", Location: "device"},
		{Route: "00000002--abc", Stamp: "2026-01-02_12-00-00", Location: "device"},
	}
	usePinnedStamps(dev, map[string]string{"0000beef--cafe000001": "2026-01-02_10-00-00"})
	if dev[0].Stamp != "2026-01-02_10-00-00" || dev[1].Stamp != "2026-01-02_12-00-00" {
		t.Fatalf("stamps = %q, %q", dev[0].Stamp, dev[1].Stamp)
	}
	stitched := []Drive{{Route: "2026-01-02_10-00-00", Stamp: "2026-01-02_10-00-00", Location: "stitched"}}
	merged := mergeDrives(dev, nil, stitched)
	for _, d := range merged {
		if d.Route == "0000beef--cafe000001" && !d.Synced {
			t.Fatal("the stitched drive still shows as not synced")
		}
	}
}
