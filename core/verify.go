package main

import (
	"fmt"
	"math"
	"os/exec"
	"strconv"
	"strings"
)

// A finished MP4 used to be judged by one thing: ffprobe reporting a positive container
// duration. That is not enough. The audio track alone keeps the duration alive, so a
// render whose VIDEO stopped after 52 of 9,600 frames — or whose frames all landed on
// 1-microsecond timestamps after the 50th, which is what `-framerate` does to a raw
// stream that declares no timing — still "passed", and the drive was marked done.
//
// So every render is now also checked on its video stream: the frame count it should
// have, and a duration that matches that frame count at the drive's frame rate (frames
// evenly spaced, not crushed together). Both come from the MP4's index.

// videoStreamFacts returns the first video stream's frame count and duration.
func videoStreamFacts(path string) (frames int, dur float64, err error) {
	if v, ok := readVideoFacts(path); ok && v.frames > 0 && v.videoDur > 0 {
		return v.frames, v.videoDur, nil
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=nb_frames,duration", "-of", "default=nw=1", path).Output()
	if err != nil {
		return 0, 0, fmt.Errorf("ffprobe could not read it: %w", err)
	}
	fOK, dOK := false, false
	for _, line := range strings.Split(string(out), "\n") {
		// Values can carry a trailing "," when the stream has side data (the 360 file).
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		v = strings.Trim(v, " ,")
		switch k {
		case "nb_frames":
			frames, err = strconv.Atoi(v)
			fOK = err == nil
		case "duration":
			dur, err = strconv.ParseFloat(v, 64)
			dOK = err == nil
		}
	}
	if !fOK || !dOK {
		return 0, 0, fmt.Errorf("no video frame count/duration in it")
	}
	return frames, dur, nil
}

// videoHeight is the first video stream's, in pixels (0 = can't tell).
func videoHeight(path string) int {
	if v, ok := readVideoFacts(path); ok && v.height > 0 {
		return v.height
	}
	out, _ := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=height", "-of", "default=nw=1:nk=1", path).Output()
	first, _, _ := strings.Cut(string(out), "\n")
	n, _ := strconv.Atoi(strings.Trim(first, " ,\r"))
	return n
}

// checkVideo requires lo <= frames <= hi and a video duration within one frame of
// frames/fps.
func checkVideo(path string, lo, hi int, fps float64) error {
	frames, dur, err := videoStreamFacts(path)
	if err != nil {
		return err
	}
	if frames < lo || frames > hi {
		if lo == hi {
			return fmt.Errorf("video has %d frames, expected %d", frames, lo)
		}
		return fmt.Errorf("video has %d frames, expected %d–%d", frames, lo, hi)
	}
	if want := float64(frames) / fps; math.Abs(dur-want) > 1/fps {
		return fmt.Errorf("video lasts %.3fs but %d frames at %g fps should last %.3fs — timestamps are wrong",
			dur, frames, fps, want)
	}
	return nil
}

// verifyVideoOutput checks a render that must contain exactly wantFrames video frames.
func verifyVideoOutput(path string, wantFrames int, fps float64) error {
	if wantFrames <= 0 {
		return fmt.Errorf("no expected frame count to check against")
	}
	return checkVideo(path, wantFrames, wantFrames, fps)
}

const endFrames = 3

// verifyExtraOutput checks a composite built from the per-camera videos in inputs. It
// should be as long as its inputs: at most endFrames shorter than the shortest (a filter may drop
// the last frame, and a Mac's hardware decoder keeps the last one or two of some videos to itself:
// 913.6 s of 913.7), and — when a camera was shifted in time to
// line it up — up to that shift longer or shorter, since a shifted input ends earlier or
// later than the others.
func verifyExtraOutput(path string, inputs []string, fps float64, shiftSecs float64) error {
	lo, hi := 0, 0
	for i, in := range inputs {
		n, _, err := videoStreamFacts(in)
		if err != nil {
			return fmt.Errorf("input %s: %w", in, err)
		}
		if i == 0 || n < lo {
			lo = n
		}
		if n > hi {
			hi = n
		}
	}
	slack := int(math.Ceil(math.Abs(shiftSecs) * fps))
	return checkVideo(path, lo-endFrames-slack, hi+slack, fps)
}
