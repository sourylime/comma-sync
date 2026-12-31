package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A clip is a short piece of one of a drive's videos, to send to somebody. It is made in the server's
// own folder, never next to the drive, and thrown away after a day.

type clipWish struct {
	Stamp string  `json:"stamp"`
	File  string  `json:"file"`
	From  float64 `json:"from"` // seconds of the video
	Long  float64 `json:"long"`
	Small bool    `json:"small"` // H.264 of a few megabytes instead of the video as it is
	Sound bool    `json:"sound"`
}

const clipMost = 300 // seconds

var (
	clipTurn = make(chan struct{}, 1) // making a small one takes the whole computer
	clipKey  = regexp.MustCompile(`^[0-9a-z]{1,16}$`)
)

func (s *viewer) clipsDir() string { return filepath.Join(s.dir, "clips") }

// makeClip answers with lines: {"at": 0.4} while it works, then where the clip is, or {"error": …}.
// When nobody waits for it any more, it stops.
func (s *viewer) makeClip(w http.ResponseWriter, r *http.Request) {
	var in clipWish
	if err := readJSON(r, &in); err != nil || !isStamp(in.Stamp) || !driveFile.MatchString(in.File) || !strings.HasPrefix(in.File, in.Stamp+"__") ||
		filepath.Ext(in.File) != ".mp4" || !(in.From >= 0 && in.From < 1e6) || !(in.Long >= 0.5 && in.Long <= clipMost) {
		http.Error(w, "not a clip", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("X-Accel-Buffering", "no")
	out := http.NewResponseController(w)
	say := func(v any) {
		fmt.Fprintf(w, "%s\n", mustJSON(v))
		_ = out.Flush()
	}
	say(map[string]float64{"at": 0})
	select {
	case clipTurn <- struct{}{}:
		defer func() { <-clipTurn }()
	case <-r.Context().Done():
		return
	}
	path, err := s.clip(r.Context(), in, func(share float64) { say(map[string]float64{"at": math.Round(share*1000) / 1000}) })
	if r.Context().Err() != nil {
		return
	}
	fi, err2 := os.Stat(path)
	if err = errors.Join(err, err2); err != nil {
		fmt.Printf("clip: %v\n", err)
		say(map[string]string{"error": "The computer couldn't make this clip."})
		return
	}
	name := filepath.Base(path)
	say(map[string]any{"address": "media/clips/" + filepath.Base(filepath.Dir(path)) + "/" + name, "name": name, "size": fi.Size()})
}

func (s *viewer) clip(ctx context.Context, in clipWish, told func(float64)) (string, error) {
	video := filepath.Join(s.folder(in.Stamp), in.File)
	fi, err := os.Stat(video)
	if err != nil {
		return "", err
	}
	kind := strings.TrimSuffix(strings.TrimPrefix(in.File, in.Stamp+"__"), ".mp4")
	round := kind == "vr360" || strings.HasSuffix(kind, "_180") || strings.HasPrefix(kind, "vr360 (") || strings.Contains(kind, "_180 (") // made anew, players would no longer know what they are
	in.Small = in.Small && !round

	// The same clip again is there already.
	sum := fnv.New64a()
	fmt.Fprintf(sum, "%s %d %d", mustJSON(in), fi.Size(), fi.ModTime().UnixNano())
	dir := filepath.Join(s.clipsDir(), strconv.FormatUint(sum.Sum64(), 36))
	at := int(in.From)
	path := filepath.Join(dir, fmt.Sprintf("%s_clip_%dm%02ds_%ds.mp4", strings.NewReplacer(".mp4", "", " (", "_", ")", "").Replace(in.File), at/60, at%60, int(math.Round(in.Long))))
	s.dropClips(24 * time.Hour)
	if fileExists(path) {
		now := time.Now()
		_ = os.Chtimes(dir, now, now)
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	part := path + ".part"
	defer func() { _, _ = os.Remove(part), os.Remove(dir) }() // the folder only goes if it is empty
	if err := cutClip(ctx, video, part, in, round, told); err != nil {
		return "", err
	}
	if round {
		if err := addSpherical(part, !strings.HasPrefix(kind, "vr360")); err != nil {
			return "", err
		}
	}
	return path, os.Rename(part, path)
}

// cutClip: as it is, a video can only be cut where a whole picture is, every second or so. The clip then
// has the little before its beginning in it as well, and says that it starts later. Nothing is taken
// along of what the video says about itself.
func cutClip(ctx context.Context, video, to string, in clipWish, round bool, told func(float64)) error {
	args := []string{"-y", "-v", "error", "-nostdin", "-progress", "pipe:1", "-nostats",
		"-ss", num(in.From), "-i", video, "-t", num(in.Long), "-map", "0:v:0", "-map_metadata", "-1", "-map_chapters", "-1"}
	if in.Sound {
		args = append(args, "-map", "0:a:0?")
	}
	if in.Small { // what every phone and messenger can play
		args = append(args, "-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-maxrate", "4M", "-bufsize", "8M", "-pix_fmt", "yuv420p", "-c:a", "aac", "-b:a", "96k")
	} else {
		args = append(args, "-c", "copy")
	}
	if !round { // addSpherical needs the index at the end
		args = append(args, "-movflags", "+faststart")
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", append(args, "-f", "mp4", to)...)
	tail := &strings.Builder{}
	cmd.Stderr = tail
	lines, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	for sc := bufio.NewScanner(lines); sc.Scan(); {
		if v, ok := strings.CutPrefix(sc.Text(), "out_time_us="); ok {
			if us, err := strconv.ParseFloat(v, 64); err == nil && us > 0 {
				told(math.Min(1, us/1e6/in.Long))
			}
		}
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(tail.String()))
	}
	if d := mp4Duration(to); d < 0.2 {
		return errors.New("there is nothing in it")
	}
	return nil
}

// dropClips throws away what was made longer ago than this.
func (s *viewer) dropClips(old time.Duration) {
	es, _ := os.ReadDir(s.clipsDir())
	for _, e := range es {
		if fi, err := e.Info(); err == nil && e.IsDir() && clipKey.MatchString(e.Name()) && time.Since(fi.ModTime()) > old {
			_ = os.RemoveAll(filepath.Join(s.clipsDir(), e.Name()))
		}
	}
}

func (s *viewer) clipFile(w http.ResponseWriter, r *http.Request) {
	key, name := r.PathValue("key"), r.PathValue("file")
	if !clipKey.MatchString(key) || !driveFile.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(s.clipsDir(), key, name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	if r.FormValue("save") != "" {
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	}
	http.ServeContent(w, r, name, fi.ModTime(), f)
}
