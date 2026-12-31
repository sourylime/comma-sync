package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// foldersOpened runs scan and returns its drives and how many folders of stage it opened.
func foldersOpened(stage string, scan func() []Drive) (drives []Drive, opened int) {
	scanOut = func(b []byte) {
		var done, total int
		if _, after, ok := strings.Cut(string(b), `"stage":"`+stage+`"`); ok {
			if n, _ := fmt.Sscanf(after, `,"done":%d,"total":%d`, &done, &total); n == 2 {
				opened = done
			}
		}
	}
	defer func() { scanOut = nil }()
	return scan(), opened
}

// age makes a folder and everything in it look untouched for a day.
func age(t *testing.T, dir string) {
	t.Helper()
	old := time.Now().Add(-24 * time.Hour)
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		os.Chtimes(filepath.Join(dir, f.Name()), old, old)
	}
	os.Chtimes(dir, old, old)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// After any change to the library, a scan that opens only changed folders must list exactly
// what a scan with nothing remembered lists.
func TestQuickScanMatchesFullScan(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	root, cache := t.TempDir(), t.TempDir()
	t.Setenv("ROOT", root)
	t.Setenv("COMMA_SYNC_CACHE_DIR", cache)
	src := t.TempDir()
	makeVideo(t, filepath.Join(src, "a.mp4"), "-c:v", "libx264", "-preset", "ultrafast")
	makeVideo(t, filepath.Join(src, "b.mp4"), "-f", "lavfi", "-i", "sine=duration=200", "-c:a", "aac", "-c:v", "libx264", "-preset", "ultrafast")
	a, err := os.ReadFile(filepath.Join(src, "a.mp4"))
	must(t, err)
	b, err := os.ReadFile(filepath.Join(src, "b.mp4"))
	must(t, err)

	const n = 60
	stamp := func(i int) string { return fmt.Sprintf("2026-10-20_08-%02d-00", i) }
	dir := func(i int) string { return filepath.Join(root, stamp(i)) }
	video := func(i int, cam string) string { return filepath.Join(dir(i), stamp(i)+"__"+cam+".mp4") }
	for i := range n {
		must(t, os.Mkdir(dir(i), 0o755))
		must(t, os.WriteFile(video(i, "road"), a, 0o644))
		must(t, os.WriteFile(video(i, "wide"), a, 0o644))
		age(t, dir(i))
	}
	check := func(what string, wantOpened int) {
		t.Helper()
		quick, opened := foldersOpened("folders", listStitched)
		t.Setenv("COMMA_SYNC_CACHE_DIR", t.TempDir())
		full := listStitched()
		t.Setenv("COMMA_SYNC_CACHE_DIR", cache)
		if !reflect.DeepEqual(quick, full) {
			t.Fatalf("%s: the quick scan lists %d drives, a full one %d, or they differ", what, len(quick), len(full))
		}
		if opened != wantOpened {
			t.Errorf("%s: opened %d folders, want %d", what, opened, wantOpened)
		}
	}
	check("first scan", n)
	check("nothing changed", recheckEach)

	must(t, os.WriteFile(video(5, "driver"), a, 0o644))
	check("a video added", recheckEach+1)
	check("still being added to", recheckEach+1) // too recent to be remembered
	age(t, dir(5))
	check("left alone since", recheckEach+1)
	check("remembered again", recheckEach)

	must(t, os.WriteFile(video(6, "vertical (2)"), a, 0o644))
	must(t, os.WriteFile(video(6, "wide_180"), a, 0o644))
	must(t, os.WriteFile(video(6, "combined")+".part", a, 0o644)) // still being made
	age(t, dir(6))
	check("extra videos added", recheckEach+1)
	extras := func() []string {
		ds := listStitched()
		return ds[slices.IndexFunc(ds, func(d Drive) bool { return d.Stamp == stamp(6) })].Extras
	}
	if got := extras(); !slices.Equal(got, []string{"vertical", "wide_180"}) {
		t.Errorf("the extra videos are %q", got)
	}
	// What an older version remembered doesn't say which there are: the folder is looked at once more.
	var c stitchedCache
	readCacheJSON(stitchedCacheName, &c)
	for d, m := range c.Folders {
		m.Form, m.Extras = 0, nil
		c.Folders[d] = m
	}
	writeCacheJSON(stitchedCacheName, c)
	check("remembered by an older version", n)
	check("and from then on", recheckEach)
	must(t, os.Remove(video(6, "wide_180")))
	must(t, os.Remove(video(6, "combined")+".part"))
	must(t, os.Remove(video(6, "vertical (2)")))
	age(t, dir(6))
	if got := extras(); len(got) != 0 {
		t.Errorf("deleted extra videos are listed: %q", got)
	}

	must(t, os.Remove(video(40, "wide")))
	check("a video deleted", recheckEach+1)
	must(t, os.WriteFile(video(41, "road")+".part", b, 0o644))
	must(t, os.Rename(video(41, "road")+".part", video(41, "road")))
	check("a video replaced", recheckEach+2)
	must(t, os.RemoveAll(dir(42)))
	check("a drive deleted", recheckEach+2)
	must(t, os.Rename(dir(43), dir(n+1)))
	check("a drive renamed", recheckEach+3)

	// Changed in place, which a folder's time doesn't show: found within a few scans.
	must(t, os.WriteFile(video(50, "road"), b, 0o644))
	age(t, dir(50))
	for range n/recheckEach + 1 {
		listStitched()
	}
	check("a video changed in place", recheckEach+2) // plus the two changed just now
}

// A video that changed but can't be read must not leave its folder looking up to date.
func TestUnreadVideoIsTriedAgain(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	root := t.TempDir()
	t.Setenv("ROOT", root)
	t.Setenv("COMMA_SYNC_CACHE_DIR", t.TempDir())
	st := "2026-10-20_08-00-00"
	d, v := filepath.Join(root, st), filepath.Join(root, st, st+"__road.mp4")
	must(t, os.Mkdir(d, 0o755))
	makeVideo(t, v, "-c:v", "libx264", "-preset", "ultrafast")
	age(t, d)
	if got := listStitched(); len(got) != 1 {
		t.Fatalf("listed %d drives", len(got))
	}
	good := os.Getenv("PATH")
	mkv := filepath.Join(t.TempDir(), "v.mkv") // needs ffprobe
	makeVideo(t, mkv, "-c:v", "libx264", "-preset", "ultrafast")
	b, err := os.ReadFile(mkv)
	must(t, err)
	must(t, os.WriteFile(v, b, 0o644))
	age(t, d)
	t.Setenv("PATH", t.TempDir())
	if got := listStitched(); len(got) != 0 {
		t.Fatal("listed a changed video from what was known about the old one")
	}
	t.Setenv("PATH", good)
	if got := listStitched(); len(got) != 1 {
		t.Fatal("the video wasn't tried again")
	}

	// One ffprobe itself calls broken is left alone for a day, not tried on every scan.
	must(t, os.WriteFile(v, []byte(strings.Repeat("not a video ", 1000)), 0o644))
	age(t, d)
	listStitched()
	if _, tried := foldersOpened("videos", listStitched); tried != 0 {
		t.Error("a broken video was tried again right away")
	}
}

func TestQuickScanOfRawChunks(t *testing.T) {
	root, chunks, cache := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("ROOT", root)
	t.Setenv("CHUNKS_DIR", chunks)
	t.Setenv("COMMA_SYNC_CACHE_DIR", cache)
	seg := func(i int) string { return filepath.Join(chunks, fmt.Sprintf("0000000%d--abcdef1234--%d", i%3, i)) }
	const n = 60
	for i := range n {
		must(t, os.Mkdir(seg(i), 0o755))
		must(t, os.WriteFile(filepath.Join(seg(i), "fcamera.hevc"), make([]byte, 5000), 0o644))
		age(t, seg(i))
	}
	byRoute := func(d []Drive) []Drive {
		slices.SortFunc(d, func(a, b Drive) int { return strings.Compare(a.Route, b.Route) })
		return d
	}
	check := func(what string, wantOpened int) {
		t.Helper()
		quick, opened := foldersOpened("chunks", listLocal)
		t.Setenv("COMMA_SYNC_CACHE_DIR", t.TempDir())
		full := listLocal()
		t.Setenv("COMMA_SYNC_CACHE_DIR", cache)
		if len(full) != 3 || !reflect.DeepEqual(byRoute(quick), byRoute(full)) {
			t.Fatalf("%s: quick %+v\nfull %+v", what, quick, full)
		}
		if opened != wantOpened {
			t.Errorf("%s: opened %d folders, want %d", what, opened, wantOpened)
		}
	}
	check("first scan", n)
	check("nothing changed", recheckEach)
	must(t, os.WriteFile(filepath.Join(seg(7), "ecamera.hevc"), make([]byte, 9000), 0o644))
	check("a camera added", recheckEach+1)
	must(t, os.RemoveAll(seg(9)))
	check("a segment deleted", recheckEach+1)
}

// However the folder times are read, they must agree.
func TestFolderTimes(t *testing.T) {
	dir := t.TempDir()
	for i := range 3000 { // more than one bulk answer holds
		d := filepath.Join(dir, fmt.Sprintf("folder %d é", i))
		must(t, os.Mkdir(d, 0o755))
		at := time.Unix(1_790_000_000+int64(i), int64(i)*1000)
		must(t, os.Chtimes(d, at, at))
	}
	must(t, os.WriteFile(filepath.Join(dir, "a file"), nil, 0o644))
	if err := os.Symlink(dir, filepath.Join(dir, "a link")); runtime.GOOS != "windows" { // there it takes special rights
		must(t, err)
	}
	got, err := folderTimes(dir)
	must(t, err)
	want, err := folderTimesByStat(dir)
	must(t, err)
	if len(want) != 3000 || !reflect.DeepEqual(got, want) {
		t.Fatalf("%d folders one way, %d the other, or their times differ", len(got), len(want))
	}
	if _, err := folderTimes(filepath.Join(dir, "missing")); !os.IsNotExist(err) {
		t.Fatalf("a missing folder gave %v", err)
	}
}
