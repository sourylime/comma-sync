package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

// EXTRAS_CODEC=auto makes the extra videos in whichever format this computer makes faster. No
// list of processors and cards can say which: it is H.265 on a Mac's media engine and H.264
// on a processor by itself, and an ffmpeg may lack one or the other. So both encode the same
// three seconds once, with the settings of a real one, and the answer is remembered until
// the ffmpeg or the encoder is a different one. It takes a second or two on a Mac, four on
// a computer from 2012.

const (
	codecSpeedName = "video-format.json"
	codecSpeedSize = "1920x1800" // a combined video's
)

type codecSpeed struct {
	H264 float64 `json:"h264"` // seconds
	H265 float64 `json:"h265"` // 0: it can't be made here, or it took far longer
}

// h265 says whether H.265 it is. When the two are as good as even, it is: something else may
// have been keeping the computer busy, and where H.265 is slower it is far slower.
func (c codecSpeed) h265() bool { return c.H265 > 0 && c.H265 <= c.H264*1.1 }

var h265IsFaster = sync.OnceValue(func() bool { return measuredCodecs().h265() })

func measuredCodecs() codecSpeed {
	known := map[string]codecSpeed{}
	readCacheJSON(codecSpeedName, &known)
	key := codecSpeedKey()
	if c, ok := known[key]; ok {
		return c
	}
	c, ok := measureCodecs()
	if ok {
		known[key] = c
		writeCacheJSON(codecSpeedName, known)
	}
	return c
}

// codecSpeedKey is what the answer depends on.
func codecSpeedKey() string {
	tool := "no ffmpeg"
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		if fi, err := os.Stat(p); err == nil {
			// An AppImage is somewhere new each time it runs.
			tool = fmt.Sprintf("%s %d %d", strings.TrimPrefix(p, os.Getenv("APPDIR")), fi.Size(), fi.ModTime().Unix())
		}
	}
	return strings.Join([]string{hwEncodeLabel(), fmt.Sprint(runtime.NumCPU()), tool}, " | ")
}

// measureCodecs times both. A clear difference settles it; a small one is measured again.
func measureCodecs() (c codecSpeed, ok bool) {
	var w, h int
	fmt.Sscanf(codecSpeedSize, "%dx%d", &w, &h)
	hevc := hevcEncoder(w, h)
	for round := range 2 {
		a := timeCodec(videoEncodeArgs, time.Minute)
		if a == 0 {
			return codecSpeed{}, false // no ffmpeg, or it can't: ask again next time
		}
		var b float64
		if hevc != nil {
			b = timeCodec(hevc, time.Duration(a*3*float64(time.Second))+2*time.Second)
		}
		if round == 0 || a < c.H264 {
			c.H264 = a
		}
		if round == 0 || b > 0 && (b < c.H265 || c.H265 == 0) {
			c.H265 = b
		}
		if b == 0 || a > b*1.2 || b > a*1.2 {
			break
		}
	}
	return c, true
}

// timeCodec is how many seconds three seconds of a moving test picture take. 0: it failed.
func timeCodec(with encodeArgs, limit time.Duration) float64 {
	pre, fc, label, enc := with("testsrc2=s="+codecSpeedSize+":r=20:d=3,format=yuv420p[v]", "20M", "20")
	args := append([]string{"-v", "error", "-nostdin"}, pre...)
	args = append(args, "-filter_complex", fc, "-map", label)
	args = append(append(args, enc...), "-f", "null", "-")
	ctx, stop := context.WithTimeout(context.Background(), limit)
	defer stop()
	start := time.Now()
	if exec.CommandContext(ctx, "ffmpeg", args...).Run() != nil {
		return 0
	}
	return time.Since(start).Seconds()
}

// cmdVideoFormat is what the apps' Settings show next to "Automatic": the last line it prints.
func cmdVideoFormat() {
	c := measuredCodecs()
	best := "h264"
	if c.h265() {
		best = "h265"
	}
	out, _ := json.Marshal(struct {
		Best string `json:"best"`
		codecSpeed
	}{best, c})
	fmt.Println(string(out))
}
