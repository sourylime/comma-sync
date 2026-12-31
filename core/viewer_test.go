package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math"
	"math/cmplx"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// viewerTest is a viewer of the drives in out, and its address without the last stroke.
func viewerTest(t *testing.T, out string) (*viewer, string) {
	t.Helper()
	s, err := newViewer(t.Context(), out, t.TempDir())
	must(t, err)
	srv := httptest.NewServer(s.handler())
	t.Cleanup(srv.Close)
	s.host = strings.TrimPrefix(srv.URL, "http://")
	return s, srv.URL + "/" + s.key
}

func viewerPost(t *testing.T, address, path string, body any) (int, string) {
	t.Helper()
	resp, err := http.Post(address+path, "application/json", bytes.NewReader(mustJSON(body)))
	must(t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, strings.TrimSpace(string(b))
}

// Whoever doesn't have the key gets nothing, nor does a website that has its own name point here, and
// with the key there is nothing but the drives' own files.
func TestViewerOnlyForTheApp(t *testing.T) {
	dir, stamp := pretendTrip(t)
	must(t, os.WriteFile(filepath.Join(filepath.Dir(dir), "secret.mp4"), []byte("private"), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("private"), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, stamp+"__road.mp4"), []byte("0123456789"), 0o644))
	s, address := viewerTest(t, filepath.Dir(dir))
	get := func(url, host string) int {
		req, _ := http.NewRequest("GET", url, nil)
		if host != "" {
			req.Host = host
		}
		resp, err := http.DefaultTransport.RoundTrip(req)
		must(t, err)
		resp.Body.Close()
		return resp.StatusCode
	}
	base, media := "http://"+s.host, "/media/"+stamp+"/"
	if len(s.key) < 20 {
		t.Errorf("the key is only %d letters", len(s.key))
	}
	must(t, os.WriteFile(filepath.Join(dir, stamp+"__combined (2).mp4"), []byte("0123456789"), 0o644)) // in another arrangement
	if c := get(address+media+stamp+"__combined%20(2).mp4", ""); c != 200 {
		t.Errorf("another arrangement: %d", c)
	}
	if c := get(address+media+stamp+"__road.mp4", ""); c != 200 {
		t.Fatalf("with the key: %d", c)
	}
	for _, u := range []string{"/", media + stamp + "__road.mp4", "/api/drive?stamp=" + stamp, "/" + s.key, "/" + strings.ToLower(s.key) + "/", "/x/../" + stamp} {
		if c := get(base+u, ""); c != 403 {
			t.Errorf("%s without the key: %d", u, c)
		}
	}
	if c := get(address+"/", "example.com"); c != 403 {
		t.Errorf("by another name: %d", c)
	}
	for _, u := range []string{media + "notes.txt", media + "..%2Fsecret.mp4", "/media/..%2F" + stamp + "/" + stamp + "__road.mp4", "/media/clips/..%2F../" + stamp + "__road.mp4", "/viewer.go", "/..%2Fmain.go"} {
		if c := get(address+u, ""); c == 200 {
			t.Errorf("%s was given out", u)
		}
	}
}

// Everything the pages name is there.
func TestViewerPagesAreWhole(t *testing.T) {
	_, address := viewerTest(t, t.TempDir())
	names := regexp.MustCompile(`(?:from|import) "\./([^"]+)"|(?:src|href)="([^"]+)"`)
	n := 0
	must(t, fs.WalkDir(viewerFiles, "viewer", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, _ := fs.ReadFile(viewerFiles, p)
		for _, m := range names.FindAllStringSubmatch(string(b), -1) {
			n++
			resp, err := http.Get(address + "/" + m[1] + m[2])
			must(t, err)
			resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Errorf("%s names %s%s: %d", p, m[1], m[2], resp.StatusCode)
			}
		}
		return nil
	}))
	if n < 5 {
		t.Errorf("only %d names found", n)
	}
}

func TestViewerKeepsChoices(t *testing.T) {
	_, address := viewerTest(t, t.TempDir())
	if code, b := viewerPost(t, address, "/api/kept", map[string]any{"subtitleSize": 1.35}); code != 200 {
		t.Fatal(code, b)
	}
	if code, _ := viewerPost(t, address, "/api/kept", strings.Repeat("x", 5000)); code == 200 {
		t.Error("anything at all is kept")
	}
	resp, err := http.Get(address + "/api/kept")
	must(t, err)
	defer resp.Body.Close()
	if b, _ := io.ReadAll(resp.Body); strings.TrimSpace(string(b)) != `{"subtitleSize":1.35}` {
		t.Errorf("%s", b)
	}
}

func TestViewerDrive(t *testing.T) {
	dir, stamp := pretendTrip(t)
	_, address := viewerTest(t, filepath.Dir(dir))
	must(t, os.WriteFile(filepath.Join(dir, stamp+"__road.mp4"), []byte("0123456789"), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("private"), 0o644))
	resp, err := http.Get(address + "/api/drive?stamp=" + stamp)
	must(t, err)
	defer resp.Body.Close()
	var d struct {
		Files []viewFile
		Track *viewTrack
	}
	must(t, json.NewDecoder(resp.Body).Decode(&d))
	if len(d.Files) != 2 || d.Files[0].Kind != "road" || d.Files[1].Kind != "track" || d.Track == nil || len(d.Track.Points) != 60 {
		t.Fatalf("%+v", d)
	}
	if a, b := d.Track.Points[0], toWorld(gpsPoint{lat: 37, lon: -122}); math.Hypot(a[1]-b[0], a[2]-b[1]) > 1e-8 {
		t.Errorf("it begins at %v, not %v", a, b)
	}
	req, _ := http.NewRequest("GET", address+"/media/"+stamp+"/"+stamp+"__road.mp4", nil)
	req.Header.Set("Range", "bytes=3-5") // as players ask
	part, err := http.DefaultClient.Do(req)
	must(t, err)
	defer part.Body.Close()
	if b, _ := io.ReadAll(part.Body); part.StatusCode != 206 || string(b) != "345" {
		t.Errorf("%d %q", part.StatusCode, b)
	}
}

// The track is found again in the pictures of a video that began earlier.
func TestViewerFitsTrackToPictures(t *testing.T) {
	const late, long = 41.0, 400.0
	var pts []gpsPoint
	at, p := complex(0, 0), 0.0
	turning := func(s float64) float64 { // left and right, here and there
		if k := math.Mod(s, 47); k < 6 {
			return 0.25 * math.Cos(math.Floor(s/47)*2.3)
		}
		return 0
	}
	for i := range 320 {
		pts = append(pts, gpsPoint{lat: 37 + real(at)/metersPerDegree, lon: -122 + imag(at)/(metersPerDegree*math.Cos(37*math.Pi/180)), t: 1_766_000_000_000 + int64(i)*1000})
		p += turning(float64(i))
		at += cmplx.Rect(12, p)
	}
	looks := make([]look, 0, 2000)
	for s := 0.1; s < long; s += 0.2 {
		l := look{at: s, turned: 0.004 * math.Sin(s*3)}
		if s > late {
			l.turned += turning(s-late) * 0.05
		}
		if int(s*5)%97 == 0 {
			l.turned = 0.12 // a light flashes by
		}
		looks = append(looks, l)
	}
	if got, agree, ok := fitTrack(looks, long, pts); !ok || math.Abs(got-late) > 1 {
		t.Errorf("%.1f s (%.2f, %v), not %.0f", got, agree, ok, late)
	}
	for i := range looks {
		looks[i].turned = 0.004 * math.Sin(looks[i].at*3)
	}
	if got, agree, ok := fitTrack(looks, long, pts); ok {
		t.Errorf("pictures without a turn gave %.1f s (%.2f)", got, agree)
	}
}

func TestViewerSeesTurns(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	v := filepath.Join(t.TempDir(), "v.mp4")
	if b, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "mandelbrot=size=640x400:rate=20:end_scale=2.9:start_scale=3", "-t", "8", "-vf", "scroll=horizontal=0.005", "-c:v", "libx264", "-preset", "ultrafast", v).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, b)
	}
	looks := lookAt(t.Context(), v, 8)
	if len(looks) < 35 {
		t.Fatalf("%d pictures", len(looks))
	}
	for _, l := range looks[5:30] {
		if math.Abs(math.Abs(l.turned)-0.02) > 0.007 || l.turned*looks[5].turned < 0 {
			t.Errorf("at %.1f s: %.4f of its width, not 0.02", l.at, l.turned)
		}
	}
}

// With its index first a video is the same video.
func TestViewerQuickVideo(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	sums := func(p string) string {
		b, err := exec.Command("ffmpeg", "-v", "error", "-i", p, "-map", "0", "-c", "copy", "-f", "framemd5", "-").CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, b)
		}
		return string(b)
	}
	read := func(p string) ([]byte, *joined) {
		f, err := os.Open(p)
		must(t, err)
		defer f.Close()
		fi, _ := f.Stat()
		r := quickVideo(p, f, fi)
		b, err := io.ReadAll(r)
		must(t, err)
		j, _ := r.(*joined)
		if j != nil { // any piece of it, as players ask
			for _, at := range []int64{0, 30, int64(len(j.parts[0].(bytesAt))) + 100, fi.Size() - 50} {
				if n, err := j.Seek(at, io.SeekStart); n != at || err != nil {
					t.Fatal(n, err)
				}
				piece := make([]byte, 40)
				if _, err := io.ReadFull(j, piece); err != nil || !bytes.Equal(piece, b[at:at+40]) {
					t.Errorf("at %d: %v", at, err)
				}
			}
		}
		return b, j
	}
	sound := []string{"-f", "lavfi", "-i", "sine=duration=90", "-c:a", "aac", "-c:v", "libx264", "-preset", "ultrafast"}
	back, front := filepath.Join(dir, "back.mp4"), filepath.Join(dir, "front.mp4")
	makeVideo(t, back, sound...)
	makeVideo(t, front, append(slices.Clone(sound), "-movflags", "+faststart")...)
	b, j := read(back)
	if j == nil || bytes.Index(b, []byte("moov")) > bytes.Index(b, []byte("mdat")) {
		t.Fatal("the index isn't first")
	}
	out := filepath.Join(dir, "out.mp4")
	must(t, os.WriteFile(out, b, 0o644))
	if sums(out) != sums(back) {
		t.Error("it is another video")
	}
	if b, j := read(front); j != nil || !bytes.Equal(b, func() []byte { b, _ := os.ReadFile(front); return b }()) {
		t.Error("one that was right already was changed")
	}
	whole, _ := os.ReadFile(back)
	must(t, os.WriteFile(out, whole[:len(whole)-100], 0o644))
	if b, j := read(out); j != nil || len(b) != len(whole)-100 {
		t.Error("one that is cut short isn't left alone")
	}
}

// A clip begins at the very picture asked for, says nothing about where it is from, and stays out of the
// drive's folder.
func TestViewerClip(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir, stamp := pretendTrip(t)
	s, address := viewerTest(t, filepath.Dir(dir))
	at := func(kind string) string { return filepath.Join(dir, stamp+"__"+kind+".mp4") }
	if b, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=320x200:rate=20", "-f", "lavfi", "-i", "sine", "-t", "20",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-g", "30", "-bf", "0", "-c:a", "aac", "-metadata", "comment=csync-segs=2", "-f", "mp4", at("road")).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, b)
	}
	b, err := os.ReadFile(at("road"))
	must(t, err)
	must(t, os.WriteFile(at("vr360"), b, 0o644))
	before, _ := os.ReadDir(dir)
	probe := func(args ...string) string {
		b, err := exec.Command("ffprobe", append([]string{"-v", "error", "-of", "csv=p=0"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, b)
		}
		return strings.TrimSpace(string(b))
	}
	picture := func(p string, args ...string) string {
		b, err := exec.Command("ffmpeg", append(append([]string{"-v", "error"}, args...), "-i", p, "-an", "-frames:v", "1", "-f", "framemd5", "-")...).Output()
		must(t, err)
		return string(b[bytes.LastIndexByte(bytes.TrimSpace(b), ',')+1:])
	}
	ask := func(w clipWish) (path string) {
		t.Helper()
		w.Stamp = stamp
		code, said := viewerPost(t, address, "/api/clip", w)
		var got struct {
			Address, Name, Error string
			Size                 int64
		}
		must(t, json.Unmarshal([]byte(said[strings.LastIndexByte(said, '\n')+1:]), &got))
		if code != 200 || got.Error != "" || got.Address == "" {
			t.Fatalf("%d %s", code, said)
		}
		resp, err := http.Get(address + "/" + got.Address)
		must(t, err)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 || int64(len(b)) != got.Size {
			t.Fatalf("%d, %d bytes and not %d", resp.StatusCode, len(b), got.Size)
		}
		path = filepath.Join(t.TempDir(), got.Name)
		must(t, os.WriteFile(path, b, 0o644))
		return path
	}
	road := stamp + "__road.mp4"
	whole := ask(clipWish{File: road, From: 7.35, Long: 5, Sound: true})
	if d := mp4Duration(whole); math.Abs(d-5) > 0.1 {
		t.Errorf("it is %v s long", d)
	}
	if picture(whole) != picture(at("road"), "-ss", "7.35") {
		t.Error("it begins at another picture")
	}
	if tags := probe("-show_entries", "format_tags=comment", whole); tags != "" {
		t.Errorf("it says %q", tags)
	}
	small := ask(clipWish{File: road, From: 7.35, Long: 5, Small: true})
	if got := probe("-show_entries", "stream=codec_name", small); got != "h264" {
		t.Errorf("without sound it has %q", got)
	}
	if n := probe("-count_packets", "-select_streams", "v", "-show_entries", "stream=nb_read_packets", small); n != "100" {
		t.Errorf("%s pictures", n)
	}
	if b, _ := os.ReadFile(ask(clipWish{File: stamp + "__vr360.mp4", From: 3, Long: 4, Small: true, Sound: true})); !bytes.Contains(b, sphericalUUID) {
		t.Error("players won't know that it is a 360 video")
	}
	if after, _ := os.ReadDir(dir); len(after) != len(before) {
		t.Error("something was written next to the drive")
	}
	for _, bad := range []clipWish{{File: road, Long: 900}, {File: road, From: -1, Long: 5}, {File: "../" + road, Long: 5}, {File: stamp + "__track.gpx", Long: 5}} {
		bad.Stamp = stamp
		if code, _ := viewerPost(t, address, "/api/clip", bad); code != 400 {
			t.Errorf("%+v: %d", bad, code)
		}
	}
	if _, said := viewerPost(t, address, "/api/clip", clipWish{Stamp: stamp, File: stamp + "__wide.mp4", Long: 5}); !strings.Contains(said, "error") {
		t.Errorf("one that isn't there: %s", said)
	}
	if es, _ := os.ReadDir(s.clipsDir()); len(es) != 3 {
		t.Errorf("%d clips are kept", len(es))
	}
	s.dropClips(0)
	if es, _ := os.ReadDir(s.clipsDir()); len(es) != 0 {
		t.Errorf("%d clips are left", len(es))
	}
}

// The map comes in pieces of any shape, from a downloaded map with no internet, without the route on it.
func TestViewerMapSheet(t *testing.T) {
	dir, stamp := pretendTrip(t)
	_, address := viewerTest(t, filepath.Dir(dir))
	near := toWorld(readTrack(tripPath(dir, stamp))[0])
	newFakeWorld(t, near)
	ask := func(a sheetAsk) (head map[string]any, drawing string) {
		code, b := viewerPost(t, address, "/api/map", a)
		if code != 200 {
			t.Fatalf("%d %s", code, b)
		}
		h, d, _ := strings.Cut(b, "\n")
		must(t, json.Unmarshal([]byte(h), &head))
		return head, d
	}
	a := sheetAsk{Stamp: stamp, X: near[0], Y: near[1], Zoom: 14, W: 300, H: 700}
	if head, _ := ask(a); head["streets"] != false || head["why"] == nil {
		t.Errorf("no map is here, and the internet is gone: %v", head)
	}
	must(t, fetchRegion(t, mapRegion{ID: "test", Name: "Test", Get: 1, Cells: around(near, 2)}))
	head, drawing := ask(a) // it notices the map that came
	if head["streets"] != true || !strings.Contains(fmt.Sprint(head["credit"]), "OpenStreetMap") || !strings.Contains(drawing, "(Invented Lane) Tj") {
		t.Errorf("%v, %d bytes", head, len(drawing))
	}
	if strings.Contains(drawing, rgb(0x1f5fd6)) {
		t.Error("the route is on it")
	}
	a.Dark, a.Zoom = true, 17
	if _, d := ask(a); d == drawing || !strings.Contains(d, rgb(0x22252a)) {
		t.Error("closer and darker is the same")
	}
	for _, bad := range []sheetAsk{{}, {Stamp: "../x", X: .5, Y: .5, Zoom: 9, W: 100, H: 100}, {Stamp: stamp, X: .5, Y: .5, Zoom: 9, W: 1e9, H: 100}, {Stamp: stamp, X: .5, Y: .5, Zoom: 99, W: 100, H: 100}} {
		if code, _ := viewerPost(t, address, "/api/map", bad); code != 400 {
			t.Errorf("%+v: %d", bad, code)
		}
	}
}

// The smaller 360 video comes in pieces from wherever one watches, which make up all of it, and is
// kept for the last few videos.
func TestViewerLight(t *testing.T) {
	needFFmpeg(t)
	was := lightSize
	lightSize = [2]int{640, 320}
	t.Cleanup(func() { lightSize = was })
	dir, stamp := pretendTrip(t)
	s, address := viewerTest(t, filepath.Dir(dir))
	name := stamp + "__vr360.mp4"
	ffmpegT(t, "-f", "lavfi", "-i", "testsrc2=s=320x160:r=20:d=18.5", "-f", "lavfi", "-i", "sine=r=16000:d=18.5", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac", filepath.Join(dir, name))
	get := func(part string) (int, []byte) {
		resp, err := http.Get(address + "/light/" + stamp + "/" + name + "/" + part)
		must(t, err)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}
	code, list := get("index.m3u8")
	if code != 200 || strings.Count(string(list), ".m4s") != 10 || !strings.Contains(string(list), "#EXTINF:0.500,\n9.m4s") {
		t.Fatalf("%d %s", code, list)
	}
	_, first := get("init.mp4")
	whole := slices.Clone(first)
	pieces := map[int][]byte{}
	for _, n := range []int{6, 7, 8, 9, 0, 1, 2, 3, 4, 5} { // someone begins near the end, and then goes back
		code, b := get(fmt.Sprintf("%d.m4s", n))
		if code != 200 || len(b) < 1000 {
			t.Fatalf("piece %d: %d, %d bytes", n, code, len(b))
		}
		pieces[n] = b
	}
	for n := range 10 {
		whole = append(whole, pieces[n]...)
	}
	all := filepath.Join(t.TempDir(), "all.mp4")
	must(t, os.WriteFile(all, whole, 0o644))
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v", "-count_packets", "-show_entries", "stream=nb_read_packets,width:packet=pts_time", "-of", "csv=p=0", all).Output()
	must(t, err)
	lines := strings.Fields(string(out))
	times := map[string]bool{}
	for _, l := range lines[:len(lines)-1] {
		times[strings.Trim(l, ",")] = true
	}
	if len(times) != 370 || !strings.HasPrefix(lines[len(lines)-1], "640,370") {
		t.Errorf("%d different moments, %s", len(times), lines[len(lines)-1])
	}
	for _, bad := range []string{"10.m4s", "x.m4s", "..%2Findex.m3u8", "run"} {
		if code, _ := get(bad); code == 200 {
			t.Errorf("%s was given out", bad)
		}
	}
	mine := s.lights.dir
	for i := range 7 {
		p := filepath.Join(mine, fmt.Sprintf("other-%d", i))
		must(t, os.MkdirAll(p, 0o700))
		when := time.Now().Add(-time.Duration(10+i) * time.Hour)
		must(t, os.Chtimes(p, when, when))
	}
	get("index.m3u8")
	es, _ := os.ReadDir(mine)
	if len(es) != lightKept || !fileExists(filepath.Join(mine, "other-3")) || fileExists(filepath.Join(mine, "other-4")) {
		t.Errorf("%d are kept", len(es))
	}
	if needsLight(filepath.Join(dir, name), "vr360") {
		t.Error("a small one plays as it is")
	}
}

// Nobody watches any more: it stops, and goes on when someone does.
func TestViewerLightStops(t *testing.T) {
	needFFmpeg(t)
	size, idle := lightSize, lightIdle
	lightSize, lightIdle = [2]int{640, 320}, 200*time.Millisecond
	t.Cleanup(func() { lightSize, lightIdle = size, idle })
	dir, stamp := pretendTrip(t)
	s, address := viewerTest(t, filepath.Dir(dir))
	name := stamp + "__vr360.mp4"
	ffmpegT(t, "-f", "lavfi", "-i", "testsrc2=s=1280x640:r=20:d=400", "-c:v", "libx264", "-preset", "ultrafast", "-crf", "40", "-pix_fmt", "yuv420p", filepath.Join(dir, name))
	piece := func(n int) int {
		resp, err := http.Get(fmt.Sprintf("%s/light/%s/%s/%d.m4s", address, stamp, name, n))
		must(t, err)
		resp.Body.Close()
		return resp.StatusCode
	}
	count := func() int {
		m, _ := filepath.Glob(filepath.Join(s.lights.dir, "*", "*.m4s"))
		return len(m)
	}
	jobs := func() int { s.lights.mu.Lock(); defer s.lights.mu.Unlock(); return len(s.lights.job) }
	if c := piece(0); c != 200 {
		t.Fatal(c)
	}
	for end := time.Now().Add(8 * time.Second); jobs() > 0 && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
	}
	if jobs() > 0 {
		t.Error("it goes on although nobody asks")
	}
	was := count()
	if was >= 200 {
		t.Skip("this computer had made all of it before it could stop")
	}
	if c := piece(was + 20); c != 200 || count() <= was {
		t.Errorf("it doesn't go on: %d, %d and then %d", c, was, count())
	}
}

// A web view that can't play H.265 gets the same video as H.264, in pieces.
func TestViewerPlain(t *testing.T) {
	needFFmpeg(t)
	dir, stamp := pretendTrip(t)
	s, address := viewerTest(t, filepath.Dir(dir))
	name := stamp + "__wide_180.mp4"
	enc := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc2=s=642x402:r=20:d=5", "-c:v", "libx265", "-x265-params", "log-level=none", "-tag:v", "hvc1", "-pix_fmt", "yuv420p", filepath.Join(dir, name))
	if out, err := enc.CombinedOutput(); err != nil {
		t.Skipf("this ffmpeg can't make H.265: %s", out)
	}
	got, err := s.driveInfo(httptest.NewRequest("GET", "/api/drive?stamp="+stamp, nil))
	must(t, err)
	hevc := 0
	for _, f := range got.(map[string]any)["files"].([]viewFile) {
		if f.Hevc {
			hevc++
			if f.Name != name {
				t.Errorf("%s isn't H.265", f.Name)
			}
		}
	}
	if hevc != 1 {
		t.Errorf("%d H.265 videos", hevc)
	}
	all := []byte{}
	for _, part := range []string{"init.mp4", "0.m4s", "1.m4s", "2.m4s"} {
		resp, err := http.Get(address + "/plain/" + stamp + "/" + name + "/" + part)
		must(t, err)
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("%s: %d", part, resp.StatusCode)
		}
		all = append(all, b...)
	}
	at := filepath.Join(t.TempDir(), "all.mp4")
	must(t, os.WriteFile(at, all, 0o644))
	out, err := exec.Command("ffprobe", "-v", "error", "-count_frames", "-show_entries", "stream=codec_name,width,height,nb_read_frames", "-of", "csv=p=0", at).Output()
	must(t, err)
	if v := strings.TrimSpace(string(out)); v != "h264,642,402,100" {
		t.Errorf("it is %s", v)
	}
	out, err = exec.Command("ffprobe", "-v", "error", "-select_streams", "v", "-show_entries", "packet=pts_time", "-of", "csv=p=0", at).Output()
	must(t, err)
	if first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n"); strings.Trim(first, ",\r") != "0.000000" {
		t.Errorf("it begins at %s", first)
	}
}

// A computer that makes it slower than it plays shows the video itself.
func TestViewerLightTooSlow(t *testing.T) {
	l := &lights{slow: time.Now().Add(time.Minute)}
	if !l.tooSlow() {
		t.Error("it was")
	}
	if l.wait(t.Context(), filepath.Join(t.TempDir(), "0.m4s"), "x.mp4", t.TempDir(), 0, 5, false) {
		t.Error("nothing was made")
	}
	if (&lights{}).tooSlow() {
		t.Error("nothing was tried yet")
	}
}

func TestWholeHead(t *testing.T) {
	box := func(kind string, n int) []byte {
		b := make([]byte, 8+n)
		binary.BigEndian.PutUint32(b, uint32(len(b)))
		copy(b[4:], kind)
		return b
	}
	whole := append(box("ftyp", 16), box("moov", 100)...)
	if !wholeHead(whole) {
		t.Error("it is whole")
	}
	for _, b := range [][]byte{nil, whole[:len(whole)-1], whole[:24], append(whole[:len(whole):len(whole)], 0, 0, 0), make([]byte, 40)} {
		if wholeHead(b) {
			t.Errorf("%d bytes aren't", len(b))
		}
	}
}

// A player may ask for the beginning and for the middle at once. Each gets it, one after the other.
func TestViewerLightTakesTurns(t *testing.T) {
	needFFmpeg(t)
	size := lightSize
	lightSize = [2]int{640, 320}
	t.Cleanup(func() { lightSize = size })
	dir, stamp := pretendTrip(t)
	_, address := viewerTest(t, filepath.Dir(dir))
	name := stamp + "__vr360.mp4"
	ffmpegT(t, "-f", "lavfi", "-i", "testsrc2=s=1280x640:r=20:d=300", "-c:v", "libx264", "-preset", "ultrafast", "-crf", "40", "-pix_fmt", "yuv420p", filepath.Join(dir, name))
	for _, way := range []string{"light", "plain"} {
		var all sync.WaitGroup
		for i, part := range []string{"init.mp4", "init.mp4?then=100", "0.m4s", "100.m4s", "50.m4s"} {
			all.Go(func() {
				time.Sleep(time.Duration(i) * 60 * time.Millisecond)
				ctx, stop := context.WithTimeout(t.Context(), 40*time.Second)
				defer stop()
				req, _ := http.NewRequestWithContext(ctx, "GET", address+"/"+way+"/"+stamp+"/"+name+"/"+part, nil)
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Errorf("%s %s: %v", way, part, err)
					return
				}
				resp.Body.Close()
				if resp.StatusCode != 200 {
					t.Errorf("%s %s: %d", way, part, resp.StatusCode)
				}
			})
		}
		all.Wait()
	}
}

// On Windows a file can't always be opened in the very moment it was put in place. It is asked for right then.
func TestViewerSendsWhatIsNew(t *testing.T) {
	dir := t.TempDir()
	for i := range 400 {
		file := piece(dir, i)
		must(t, os.WriteFile(file+".part", []byte("a piece"), 0o600))
		go os.Rename(file+".part", file)
		for !fileExists(file) {
			runtime.Gosched()
		}
		w := httptest.NewRecorder()
		serveNew(w, httptest.NewRequest("GET", "/", nil), file)
		if w.Code != 200 || w.Body.String() != "a piece" {
			t.Fatalf("%d: %d %q", i, w.Code, w.Body)
		}
	}
	w := httptest.NewRecorder()
	ctx, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stop()
	if serveNew(w, httptest.NewRequestWithContext(ctx, "GET", "/", nil), piece(dir, 400)); w.Code != 404 {
		t.Errorf("one that isn't there: %d", w.Code)
	}
}
