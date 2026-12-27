package main

import (
	"encoding/binary"
	"math"
	"math/cmplx"
	"slices"
	"sort"
)

// The comma often has no GPS fix for the first half minute of a drive or more, so a track of
// fixes alone starts down the road. Its logs also say how fast the car went and which way it
// was turning (livePose, from the camera and the motion sensors), from the first seconds to the
// last. From the first fix that is followed backwards to where the drive began, and from the
// last one forwards to where it ended.
//
// The first fixes themselves can be a hundred meters off while the GPS settles, so the fix it
// starts from is the first that the ones after it agree with. If none is (the calibration was
// off, or the layout ever changes), the track is the fixes alone, as before.

const (
	livePoseEvent = 127     // its place among the log's events
	motionCheck   = 60.0    // seconds of fixes that must agree with the motion, at least
	motionLongest = 4 * 60. // and at most, when the car hardly moved in them
	motionReach   = 100.0   // meters the car must have got away in them, to tell the direction
	motionOff     = 8.0     // meters the two may differ, on average,
	motionOffPer  = 0.015   // and for every meter driven
	motionMost    = 5 * 60. // seconds that are worked out at most: the error grows
	motionSkip    = 1.5     // seconds without a fix that are left as they are
	motionSettle  = 3 * 60. // seconds of fixes that may be wrong before the GPS has settled
)

// motion is the car's movement at one moment of the log: speed ahead and to the right (m/s)
// and heading (radians, clockwise; only its changes are used).
type motion struct {
	at           float64 // s, the log's clock
	ahead, right float64
	yaw          float64
}

// motionFromEvent reads a livePose: its first two pointers lead to the orientation and the
// velocity, each three Float32 with their deviations and a "valid" bit.
func motionFromEvent(seg []byte) (motion, bool) {
	ev, dw, pw, ok := structAt(seg, 0)
	if !ok || dw < 2 || pw == 0 || binary.LittleEndian.Uint16(seg[ev*8+8:]) != livePoseEvent {
		return motion{}, false
	}
	st, sdw, spw, ok := structAt(seg, ev+dw)
	if !ok || spw < 2 {
		return motion{}, false
	}
	part := func(i int) (v [3]float64, ok bool) {
		at, w, _, ok := structAt(seg, st+sdw+i)
		if !ok || w < 4 || seg[at*8+24]&1 == 0 {
			return v, false
		}
		for k := range v {
			v[k] = float64(math.Float32frombits(binary.LittleEndian.Uint32(seg[at*8+4*k:])))
			if math.IsNaN(v[k]) || math.Abs(v[k]) > 100 {
				return v, false
			}
		}
		return v, true
	}
	turn, ok1 := part(0)
	speed, ok2 := part(1)
	if !ok1 || !ok2 || math.Abs(turn[2]) > 2*math.Pi {
		return motion{}, false
	}
	return motion{at: float64(binary.LittleEndian.Uint64(seg[ev*8:])) / 1e9, ahead: speed[0], right: speed[1], yaw: turn[2]}, true
}

// driven adds the movements up: meters north and east since the first one, in the motion's own
// idea of north.
func driven(ms []motion) []complex128 {
	out := make([]complex128, len(ms))
	step := func(m motion) complex128 {
		s, c := math.Sincos(m.yaw)
		return complex(m.ahead*c-m.right*s, m.ahead*s+m.right*c)
	}
	for i := 1; i < len(ms); i++ {
		dt := ms[i].at - ms[i-1].at
		out[i] = out[i-1] + (step(ms[i-1])+step(ms[i]))*complex(dt/2, 0)
	}
	return out
}

// followed is the path's position at a moment, between two movements.
func followed(ms []motion, p []complex128, at float64) (complex128, bool) {
	i := sort.Search(len(ms), func(i int) bool { return ms[i].at >= at })
	if i == len(ms) || (i == 0 && ms[0].at > at) {
		return 0, false
	}
	if i == 0 {
		return p[0], true
	}
	dt := ms[i].at - ms[i-1].at
	if dt <= 0 || dt > 3 {
		return 0, false
	}
	return p[i-1] + (p[i]-p[i-1])*complex((at-ms[i-1].at)/dt, 0), true
}

// fillEnds adds the start and the end the GPS missed. pts are the drive's fixes and ms its
// movements, both in order.
func fillEnds(pts []gpsPoint, ms []motion) []gpsPoint {
	if len(pts) < 10 || len(ms) < 10 {
		return pts
	}
	p := driven(ms)
	var before, after []gpsPoint
	from := 0
	if n, dir, ok := settledAt(pts, ms, p); ok {
		first := pts[n]
		if begin := ms[0].at; n > 0 || begin < first.mono-motionSkip {
			before, from = workedOut(first, ms, p, dir, math.Max(begin, first.mono-motionMost), first.mono-0.5), n
		}
	}
	// By the end the GPS has long settled, so its last fix stands.
	last := pts[len(pts)-1]
	if end := ms[len(ms)-1].at; end > last.mono+motionSkip {
		back := slices.Clone(pts)
		slices.Reverse(back)
		if _, dir, ok := settledAt(back, ms, p); ok {
			after = workedOut(last, ms, p, dir, last.mono+1, math.Min(end, last.mono+motionMost))
		}
	}
	return slices.Concat(before, pts[from:], after)
}

// settledAt is the first fix the ones after it (in pts' order) agree with, and the direction
// they give.
func settledAt(pts []gpsPoint, ms []motion, p []complex128) (int, complex128, bool) {
	for n := range pts {
		if math.Abs(pts[n].mono-pts[0].mono) > motionSettle {
			break
		}
		if dir, ok := direction(pts[n:], ms, p); ok {
			return n, dir, true
		}
	}
	return 0, 0, false
}

// direction finds how far the motion's north is turned from the real one, from the fixes
// nearest pts[0], and whether the two paths agree.
func direction(pts []gpsPoint, ms []motion, p []complex128) (complex128, bool) {
	var g, m []complex128
	var reach, went float64
	for _, q := range pts {
		took := math.Abs(q.mono - pts[0].mono)
		if took > motionLongest || took > motionCheck && reach >= motionReach {
			break
		}
		if at, ok := followed(ms, p, q.mono); ok {
			g, m = append(g, metersFrom(pts[0], q)), append(m, at)
			reach = math.Max(reach, cmplx.Abs(g[len(g)-1]))
			if n := len(m); n > 1 {
				went += cmplx.Abs(m[n-1] - m[n-2])
			}
		}
	}
	if len(g) < 10 || reach < motionReach {
		return 0, false
	}
	// Both from the first fix on: it is where the rest is worked out from, so it has to fit.
	var turn complex128
	var size float64
	for i := range g {
		a := m[i] - m[0]
		turn += g[i] * cmplx.Conj(a)
		size += real(a * cmplx.Conj(a))
	}
	if size == 0 || turn == 0 {
		return 0, false
	}
	if scale := cmplx.Abs(turn) / size; scale < 0.93 || scale > 1.07 {
		return 0, false
	}
	turn /= complex(cmplx.Abs(turn), 0)
	var off float64
	for i := range g {
		d := g[i] - (m[i]-m[0])*turn
		off += real(d * cmplx.Conj(d))
	}
	return turn, math.Sqrt(off/float64(len(g))) < motionOff+motionOffPer*went
}

// workedOut are the places from one moment to another, one a second, starting from a fix.
func workedOut(fix gpsPoint, ms []motion, p []complex128, dir complex128, from, to float64) []gpsPoint {
	at, ok := followed(ms, p, fix.mono)
	if !ok {
		return nil
	}
	var out []gpsPoint
	add := func(t float64) {
		if q, ok := followed(ms, p, t); ok {
			d := (q - at) * dir
			north, east := real(d), imag(d)
			out = append(out, gpsPoint{lat: fix.lat + north/metersPerDegree, lon: fix.lon + east/(metersPerDegree*math.Cos(fix.lat*math.Pi/180)),
				alt: fix.alt, t: fix.t + int64((t-fix.mono)*1000), mono: t, worked: true})
		}
	}
	for t := from; t < to; t++ {
		add(t)
	}
	if to > fix.mono {
		add(to) // where it ended, exactly
	}
	return out
}

const metersPerDegree = 111_195.0

func metersFrom(a, b gpsPoint) complex128 {
	return complex((b.lat-a.lat)*metersPerDegree, (b.lon-a.lon)*metersPerDegree*math.Cos(a.lat*math.Pi/180))
}
