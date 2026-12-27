package main

import (
	"os"
	"path/filepath"
	"sort"
	"time"
)

// Scanning again used to open every drive folder and look at every video in it, thousands
// of questions to a network drive just to learn that nothing had changed. A folder's own
// modification time changes whenever a file in it is added, removed or renamed, and
// everything Comma Sync writes is renamed into place, so one listing of the footage folder
// with those times says which drive folders are worth opening. The rest are answered from
// what this computer remembers.
//
// Two things a folder's time can't show are covered separately:
//   - A file still being written (someone copying a video in by hand): a folder is only
//     remembered once it, and everything in it, has been left alone for settleTime.
//   - A file changed in place, or a drive that doesn't keep folder times properly: every
//     scan also opens the recheckEach folders it has gone longest without opening, so the
//     whole library is looked at again over time without any one scan being slow.

const (
	settleTime  = 10 * time.Minute
	recheckEach = scanWorkers // one round of the workers
)

// folderMemo is when a folder was last opened and what its modification time was then.
type folderMemo struct {
	MTime   int64 `json:"mtime"`   // UnixNano
	Checked int64 `json:"checked"` // Unix
}

// settled reports whether something last changed at newest (UnixNano) can be remembered. A
// time in the future (a drive whose clock is ahead) never is, so it is always looked at.
func settled(newest int64) bool {
	return newest > 0 && newest < time.Now().Add(-settleTime).UnixNano()
}

// unchanged says, for each folder, whether its memo still stands: same modification time,
// and not one of those due another look. A zero memo is a folder not remembered.
func unchanged(memos []folderMemo, mtimes []int64) []bool {
	ok := make([]bool, len(memos))
	var same []int
	for i, m := range memos {
		if m.MTime != 0 && m.MTime == mtimes[i] {
			ok[i] = true
			same = append(same, i)
		}
	}
	sort.SliceStable(same, func(a, b int) bool { return memos[same[a]].Checked < memos[same[b]].Checked })
	for _, i := range same[:min(len(same), recheckEach)] {
		ok[i] = false
	}
	return ok
}

// folderTimesByStat lists the folders in dir with their modification times, asking about
// each one. On Windows the listing carries times too, but NTFS brings those up to date late:
// a video just added didn't show, so there too every folder is asked itself.
func folderTimesByStat(dir string) (map[string]int64, error) {
	all, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var entries []os.DirEntry
	for _, e := range all {
		if e.IsDir() {
			entries = append(entries, e)
		}
	}
	times := make([]int64, len(entries))
	inParallel("", len(entries), func(i int) {
		if fi, err := os.Lstat(filepath.Join(dir, entries[i].Name())); err == nil {
			times[i] = fi.ModTime().UnixNano()
		}
	})
	out := make(map[string]int64, len(entries))
	for i, e := range entries {
		out[e.Name()] = times[i]
	}
	return out, nil
}

func sortedKeys(m map[string]int64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
