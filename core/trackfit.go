package main

import (
	"context"
	"io"
	"math"
	"math/cmplx"
	"os/exec"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"
)

// Where in a drive's video its GPS track begins, for a track that doesn't say so itself (before
// track 3, see writeGPX): from the pictures. When the car turns they move sideways, and the track
// knows when it turned. The two are laid along each other at every place where the track fits into
// the video, and the best one counts, if it is clearly better than the others.

const (
	fitW, fitH = 160, 40          // as small as the pictures are looked at
	fitRate    = 5                // how many a second
	fitStep    = 0.1              // seconds between the places that are tried
	fitMost    = 6 * time.Minute  // looked at from each end of a long drive: the turns are mostly there
	fitPiece   = 90 * time.Second // of these, some are read at the same time
	fitLeast   = 0.35             // how well they have to agree
)

// look is how far one picture moved sideways from the one before it, in its widths.
type look struct{ at, turned float64 }

// lookAt goes through the pictures of a video that is so many seconds long.
func lookAt(ctx context.Context, video string, long float64) []look {
	var from []float64
	most, piece := fitMost.Seconds(), fitPiece.Seconds()
	for at := 0.0; at < long; at += piece {
		if at < most || at >= long-most {
			from = append(from, at)
		}
	}
	parts := make([][]look, len(from))
	turns := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, at := range from {
		wg.Go(func() {
			turns <- struct{}{}
			defer func() { <-turns }()
			parts[i] = lookPiece(ctx, video, at, piece)
		})
	}
	wg.Wait()
	return slices.Concat(parts...)
}

func lookPiece(ctx context.Context, video string, from, long float64) (out []look) {
	num := func(v float64) string { return strconv.FormatFloat(v, 'f', 3, 64) }
	// The upper half, where the world is and not the car itself.
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-nostdin", "-hwaccel", "auto", "-ss", num(from), "-t", num(long), "-i", video, "-map", "0:v:0", "-an",
		"-vf", "fps="+strconv.Itoa(fitRate)+",crop=iw:ih*0.55:0:0,scale="+strconv.Itoa(fitW)+":"+strconv.Itoa(fitH)+":flags=area,format=gray", "-f", "rawvideo", "pipe:1")
	pipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return nil
	}
	pic := make([]byte, fitW*fitH)
	var was [fitW]float64
	for n := 0; ; n++ {
		if _, err := io.ReadFull(pipe, pic); err != nil {
			break
		}
		now := columns(pic)
		if n > 0 {
			out = append(out, look{from + (float64(n)-0.5)/fitRate, sideways(was, now)})
		}
		was = now
	}
	_ = cmd.Wait()
	return out
}

// columns is a picture's upper half as one line, without what changes slowly along it.
func columns(p []byte) (c [fitW]float64) {
	var s [fitW + 1]float64
	for x := range fitW {
		v := 0
		for y := range fitH {
			v += int(p[y*fitW+x])
		}
		c[x] = float64(v)
		s[x+1] = s[x] + c[x]
	}
	for x := range fitW {
		lo, hi := max(0, x-7), min(fitW, x+8)
		c[x] -= (s[hi] - s[lo]) / float64(hi-lo)
	}
	return c
}

func sideways(a, b [fitW]float64) float64 {
	best, at := -2.0, 0
	const most = fitW / 8
	var got [2*most + 1]float64
	for m := -most; m <= most; m++ {
		var ab, aa, bb float64
		for x := max(0, m); x < min(fitW, fitW+m); x++ {
			ab += a[x] * b[x-m]
			aa += a[x] * a[x]
			bb += b[x-m] * b[x-m]
		}
		v := ab / math.Sqrt(aa*bb+1)
		got[m+most] = v
		if v > best {
			best, at = v, m
		}
	}
	part := 0.0 // between two columns
	if i := at + most; i > 0 && i < 2*most {
		if d := got[i-1] - 2*got[i] + got[i+1]; d < 0 {
			part = 0.5 * (got[i-1] - got[i+1]) / d
		}
	}
	return (float64(at) + part) / fitW
}

// fitTrack finds the second of the video at which the track begins. Where the drive as a whole
// doesn't say, half of it may: the other could be in the dark.
func fitTrack(looks []look, long float64, pts []gpsPoint) (at, agree float64, ok bool) {
	at, agree, ok = fitPart(looks, long, pts)
	if h := len(looks) / 2; !ok && h > int(fitPiece.Seconds())*fitRate {
		for _, part := range [][]look{looks[:h], looks[h:]} {
			if a, v, sure := fitPart(part, long, pts); sure && (!ok || v > agree) {
				at, agree, ok = a, v, true
			}
		}
	}
	return at, agree, ok
}

func fitPart(looks []look, long float64, pts []gpsPoint) (at, agree float64, ok bool) {
	turn := trackTurns(pts)
	if len(turn)*fitRate < 20 || len(looks) < 20*fitRate {
		return 0, 0, false
	}
	looks = smooth(looks)
	var all, a, b []float64
	last := math.Max(0, long-float64(len(turn)-1)*fitStep)
	for off := -2.0; off <= last+2; off += fitStep {
		a, b = a[:0], b[:0]
		for _, l := range looks {
			if i := int(math.Round((l.at - off) / fitStep)); i >= 0 && i < len(turn) {
				a, b = append(a, turn[i]), append(b, l.turned)
			}
		}
		all = append(all, alike(a, b))
	}
	best, second := 0, 0.0
	for i, v := range all {
		if v > all[best] {
			best = i
		}
	}
	for i, v := range all {
		if math.Abs(float64(i-best))*fitStep > 6 {
			second = math.Max(second, v)
		}
	}
	return -2 + float64(best)*fitStep, all[best], all[best] >= fitLeast && all[best] > second*1.2
}

// smooth takes the middle one of each second and a half: the track isn't finer, and a light that
// flashes by is no turn.
func smooth(in []look) []look {
	const r = fitRate * 3 / 4
	out := make([]look, len(in))
	var near []float64
	for i := range in {
		near = near[:0]
		for j := max(0, i-r); j <= min(len(in)-1, i+r); j++ {
			if math.Abs(in[j].at-in[i].at) < 1 {
				near = append(near, in[j].turned)
			}
		}
		slices.Sort(near)
		out[i] = look{in[i].at, near[len(near)/2]}
	}
	return out
}

// trackTurns is how fast the car turned, every fitStep seconds of its track.
func trackTurns(pts []gpsPoint) []float64 {
	if len(pts) < 2 {
		return nil
	}
	n := int(float64(pts[len(pts)-1].t-pts[0].t)/1000/fitStep) + 1
	if n < 2 || n > 1<<20 {
		return nil
	}
	pos := func(s float64) complex128 {
		t := pts[0].t + int64(s*1000)
		i := sort.Search(len(pts), func(i int) bool { return pts[i].t >= t })
		if i == 0 || i == len(pts) {
			return metersFrom(pts[0], pts[min(i, len(pts)-1)])
		}
		a, b := metersFrom(pts[0], pts[i-1]), metersFrom(pts[0], pts[i])
		return a + (b-a)*complex(float64(t-pts[i-1].t)/float64(max(1, pts[i].t-pts[i-1].t)), 0)
	}
	turn := make([]float64, n)
	for i := range n {
		s := float64(i) * fitStep
		before, after := pos(s)-pos(s-1.5), pos(s+1.5)-pos(s)
		if cmplx.Abs(before) > 1 && cmplx.Abs(after) > 1 && cmplx.Abs(before)+cmplx.Abs(after) > 4.5 {
			turn[i] = math.Max(-0.8, math.Min(0.8, cmplx.Phase(after*cmplx.Conj(before))/1.5))
		}
	}
	return turn
}

// alike is the correlation of two rows of numbers.
func alike(a, b []float64) float64 {
	n := float64(len(a))
	if n < 10 {
		return 0
	}
	var sa, sb, saa, sbb, sab float64
	for i := range a {
		sa, sb = sa+a[i], sb+b[i]
		saa, sbb, sab = saa+a[i]*a[i], sbb+b[i]*b[i], sab+a[i]*b[i]
	}
	va, vb := saa-sa*sa/n, sbb-sb*sb/n
	if va < 1e-9 || vb < 1e-12 {
		return 0
	}
	return (sab - sa*sb/n) / math.Sqrt(va*vb)
}
