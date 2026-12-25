package main

import (
	"encoding/binary"
	"os"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// folderTimes lists the folders in dir with their modification times (UnixNano).
//
// macOS can return names and times together, a few hundred at a time. Over a network that
// is a handful of answers instead of one per folder. Anything unexpected falls back to
// asking about each folder.
func folderTimes(dir string) (map[string]int64, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if out, ok := bulkFolderTimes(int(f.Fd())); ok {
		return out, nil
	}
	return folderTimesByStat(dir)
}

// From <sys/attr.h>.
const (
	attrName     = 0x00000001
	attrObjType  = 0x00000008
	attrModTime  = 0x00000400
	attrError    = 0x20000000
	attrReturned = 0x80000000
	objTypeDir   = 2 // VDIR
)

func bulkFolderTimes(fd int) (map[string]int64, bool) {
	attrs := unix.Attrlist{Bitmapcount: 5, Commonattr: attrReturned | attrError | attrName | attrObjType | attrModTime}
	buf := make([]byte, 256*1024)
	out := map[string]int64{}
	for {
		n, _, errno := syscall.Syscall6(unix.SYS_GETATTRLISTBULK, uintptr(fd), uintptr(unsafe.Pointer(&attrs)),
			uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0, 0)
		if errno == syscall.EINTR {
			continue
		}
		if errno != 0 {
			return nil, false
		}
		if n == 0 {
			return out, true
		}
		if !parseBulk(buf, int(n), out) {
			return nil, false
		}
	}
}

// parseBulk reads n entries: a length, which attributes follow, then those attributes in
// the order below, each on a 4-byte boundary.
func parseBulk(buf []byte, n int, out map[string]int64) bool {
	le := binary.LittleEndian
	for ; n > 0; n-- {
		if len(buf) < 24 {
			return false
		}
		size := int(le.Uint32(buf))
		if size < 24 || size > len(buf) {
			return false
		}
		e := buf[:size]
		buf = buf[size:]
		got := le.Uint32(e[4:])
		at := 24
		take := func(n int) []byte {
			if at+n > len(e) {
				return nil
			}
			at += n
			return e[at-n : at]
		}
		if got&attrError != 0 && take(4) == nil {
			return false
		}
		if got&attrName == 0 {
			return false
		}
		nameAt := at
		ref := take(8)
		if ref == nil {
			return false
		}
		from := nameAt + int(int32(le.Uint32(ref)))
		to := from + int(le.Uint32(ref[4:]))
		if from < 0 || to < from || to > len(e) {
			return false
		}
		name := strings.TrimRight(string(e[from:to]), "\x00")
		if got&attrObjType == 0 {
			return false
		}
		kind := take(4)
		if kind == nil {
			return false
		}
		if le.Uint32(kind) != objTypeDir {
			continue
		}
		var mtime int64 // 0 = not known, so the folder is always opened
		if got&attrModTime != 0 {
			ts := take(16)
			if ts == nil {
				return false
			}
			mtime = int64(le.Uint64(ts))*1e9 + int64(le.Uint64(ts[8:]))
		}
		out[name] = mtime
	}
	return true
}
