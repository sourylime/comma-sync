package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// mp4Duration returns an MP4's duration in seconds (0 if unknown).
func mp4Duration(path string) float64 {
	if v, ok := readVideoFacts(path); ok {
		return v.dur
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration",
		"-of", "default=nk=1:nw=1", path).Output()
	if err != nil {
		return 0
	}
	d, _ := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	return d
}

// stderrTail keeps the last few lines ffmpeg wrote to stderr. ffmpeg's own explanation
// of a failure used to be thrown away, leaving only "exit status 1" in the log.
type stderrTail struct {
	mu    sync.Mutex
	lines []string
	max   int
}

func (t *stderrTail) add(s string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lines = append(t.lines, s)
	if len(t.lines) > t.max {
		t.lines = t.lines[len(t.lines)-t.max:]
	}
}

func (t *stderrTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.Join(t.lines, " | ")
}

// runFFmpegProgress runs ffmpeg and reports live percentage for every render pass —
// the per-camera mux AND the long re-encodes (combined, 360/180, vertical). Without it a
// multi-hour drive renders for many minutes emitting nothing at all, which is
// indistinguishable from the app hanging.
//
// It tracks progress two ways because ffmpeg reports differently per pass:
//   - re-encodes report a valid out_time (elapsed media seconds) → percent vs totalSecs.
//   - a stream copy of raw HEVC reports out_time=N/A but a valid frame= counter →
//     percent vs totalFrames.
//
// Whichever is available is used, so both the fast copy pass and the slow encode pass
// get a moving bar. Pass 0 for a total that doesn't apply. With a progress group (extras
// rendering at once) the percent goes to the group, which reports them all together.
//
// ffmpeg's -progress stream is read from ITS OWN stdout via a pipe (never inherited),
// so it can't pollute the core's --json event stream on our stdout. Its stderr is read
// by a goroutine of its own — a pipe nobody drains fills up and stalls ffmpeg forever —
// and the last lines are attached to the error when it fails.
func runFFmpegProgress(ctx context.Context, args []string, totalSecs float64, totalFrames int, label string, pg *progressGroup) error {
	return runFFmpegProgressIn(ctx, args, nil, totalSecs, totalFrames, label, pg)
}

// runFFmpegProgressIn is runFFmpegProgress with ffmpeg's stdin fed by feed (for an input
// given as "pipe:0"). A feed error is returned in preference to ffmpeg's own: ffmpeg
// would only report a truncated input. When ctx ends, so does ffmpeg.
func runFFmpegProgressIn(ctx context.Context, args []string, feed func(io.Writer) error, totalSecs float64, totalFrames int, label string, pg *progressGroup) error {
	report := func(pct float64) {
		if pg != nil {
			pg.update(label, pct)
			return
		}
		emit(ProgressEvent{Type: "progress", Route: curRoute, Phase: "render", Percent: pct, Message: label})
	}
	full := append([]string{"-progress", "pipe:1", "-nostats"}, args...)
	orEnd()
	cmd := exec.CommandContext(ctx, "ffmpeg", full...)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	errPipe, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	var stdin io.WriteCloser
	if feed != nil {
		if stdin, err = cmd.StdinPipe(); err != nil {
			return err
		}
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	feedErr := make(chan error, 1)
	if feed != nil {
		go func() {
			e := feed(stdin)
			stdin.Close()
			feedErr <- e
		}()
	} else {
		feedErr <- nil
	}
	tail := &stderrTail{max: 20}
	var errDone sync.WaitGroup
	errDone.Add(1)
	go func() {
		defer errDone.Done()
		sc := bufio.NewScanner(errPipe)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			if s := strings.TrimSpace(sc.Text()); s != "" {
				tail.add(s)
			}
		}
		io.Copy(io.Discard, errPipe) // an over-long line stops the scanner; keep draining
	}()
	report(0)

	sc := bufio.NewScanner(pipe)
	last := -1.0
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		pct := -1.0
		switch {
		case strings.HasPrefix(line, "out_time_us="), strings.HasPrefix(line, "out_time_ms="):
			// Both keys are reported in MICROseconds (out_time_ms is a long-standing
			// ffmpeg misnomer). Reads "N/A" during a stream copy — then we fall to frame=.
			v := strings.SplitN(line, "=", 2)[1]
			if secs, e := strconv.ParseFloat(v, 64); e == nil && totalSecs > 0 {
				pct = secs / 1e6 / totalSecs * 100
			}
		case strings.HasPrefix(line, "frame="):
			if f, e := strconv.Atoi(strings.TrimPrefix(line, "frame=")); e == nil && totalFrames > 0 {
				pct = float64(f) / float64(totalFrames) * 100
			}
		default:
			continue
		}
		if pct < 0 {
			continue
		}
		if pct > 99.5 {
			pct = 99.5 // the last bit is mux/finalize; 100 comes from the caller
		}
		if pct-last >= 0.5 {
			last = pct
			report(pct)
		}
	}
	io.Copy(io.Discard, pipe)
	errDone.Wait() // both pipes must be fully read before Wait closes them
	werr := cmd.Wait()
	orEnd()
	if fe := <-feedErr; fe != nil && !errors.Is(fe, syscall.EPIPE) && !errors.Is(fe, os.ErrClosed) {
		return fmt.Errorf("feeding ffmpeg: %w", fe)
	}
	if err := werr; err != nil {
		if t := tail.String(); t != "" {
			return fmt.Errorf("%w: %s", err, t)
		}
		return err
	}
	return nil
}
