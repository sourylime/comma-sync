package main

import (
	"errors"
	"fmt"
	"path/filepath"
)

// errNoSpace: a drive hasn't room for the work about to start. Not retried — waiting
// doesn't make space — and said plainly, instead of failing partway through a file.
var errNoSpace = errors.New("not enough free space")

// spareBytes is kept free beyond the estimate, so the disk is never filled to the brim.
const spareBytes = 512 << 20

// enoughSpace checks that the volume holding dir has room for need bytes (plus a margin)
// before work that will write them starts. A volume whose free space can't be read is
// not blocked.
func enoughSpace(dir string, need int64, what string) error {
	if need <= 0 {
		return nil
	}
	free, ok := freeBytes(dir)
	if !ok || free >= need+spareBytes {
		return nil
	}
	return fmt.Errorf("%w %s: it needs about %s on the drive holding %s, and %s is free — make room and try again",
		errNoSpace, what, gb(need+spareBytes), filepath.Clean(dir), gb(free))
}

func gb(b int64) string {
	if b >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(b)/(1<<30))
	}
	return fmt.Sprintf("%.0f MB", float64(b)/(1<<20))
}

// extrasBytes estimates what the enabled derived videos take for a drive of segs
// one-minute segments, from their encode bitrates (combined 14, vertical 20,
// 360/180 by its quality) — an upper bound, as VideoToolbox stays at or under its target.
func extrasBytes(segs int) int64 {
	mbit := 0
	if withCombined() {
		mbit += 14
	}
	if withVertical() {
		mbit += 20
	}
	if with360() {
		v, q := vrChoice()
		mbit += v.mbit(q)
	}
	return int64(mbit) * 1_000_000 / 8 * int64(segs) * 60
}

// diskSpace is the room left for this user, and the size, of the volume holding path (the
// nearest existing parent is used when path doesn't exist yet). ok is false when it can't
// be told.
func diskSpace(path string) (free, total int64, ok bool) {
	for p := path; ; {
		if free, total, ok = diskSpaceAt(p); ok {
			return free, total, true
		}
		parent := filepath.Dir(p)
		if parent == p {
			return 0, 0, false
		}
		p = parent
	}
}

func freeBytes(path string) (int64, bool) {
	free, _, ok := diskSpace(path)
	return free, ok
}
