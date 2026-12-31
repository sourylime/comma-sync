package main

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"sync"
	"time"
)

// A finished video has its index (moov) at the end, where it was cheapest to write. A player far away
// then has to ask three times before it can show anything. So the viewer gets the same video with the
// index first: the file stays as it is, and only what is sent is in another order.

type quickFile struct {
	size     int64 // of the file, and when it was changed: another one is read anew
	changed  time.Time
	head     []byte // what comes before the index
	moov     []byte // the index, with the places in it moved to where things are now
	from, to int64  // the rest of the file, but for the index
	used     time.Time
}

var quick = struct {
	mu    sync.Mutex
	files map[string]*quickFile
}{files: map[string]*quickFile{}}

const moovMost = 64 << 20

// quickVideo is the video with its index first, or the file itself if it already is that way or isn't
// understood.
func quickVideo(path string, f *os.File, fi os.FileInfo) io.ReadSeeker {
	quick.mu.Lock()
	q := quick.files[path]
	if q != nil && q.size == fi.Size() && q.changed.Equal(fi.ModTime()) {
		q.used = time.Now()
		quick.mu.Unlock()
	} else {
		quick.mu.Unlock()
		var err error
		if q, err = readQuick(f, fi.Size()); err != nil {
			q = &quickFile{}
		}
		q.size, q.changed, q.used = fi.Size(), fi.ModTime(), time.Now()
		quick.mu.Lock()
		quick.files[path] = q
		for len(quick.files) > 60 { // about ten drives
			old := ""
			for p, o := range quick.files {
				if old == "" || o.used.Before(quick.files[old].used) {
					old = p
				}
			}
			delete(quick.files, old)
		}
		quick.mu.Unlock()
	}
	if q.moov == nil {
		return f
	}
	return &joined{parts: []io.ReaderAt{bytesAt(q.head), bytesAt(q.moov), io.NewSectionReader(f, q.from, q.to-q.from)},
		sizes: []int64{int64(len(q.head)), int64(len(q.moov)), q.to - q.from}}
}

var errNotQuick = errors.New("nothing to put in another order")

func readQuick(f io.ReaderAt, size int64) (*quickFile, error) {
	var moovAt, moovSize, dataAt int64 = -1, 0, -1
	for at := int64(0); at < size; {
		var h [16]byte
		if _, err := f.ReadAt(h[:], at); err != nil && !(errors.Is(err, io.EOF) && at+8 <= size) {
			return nil, err
		}
		n := int64(binary.BigEndian.Uint32(h[:]))
		if n == 1 {
			n = int64(binary.BigEndian.Uint64(h[8:]))
		} else if n == 0 {
			n = size - at
		}
		if n < 8 || at+n > size {
			return nil, errNotQuick
		}
		switch string(h[4:8]) {
		case "moov":
			moovAt, moovSize = at, n
		case "mdat", "free", "skip", "wide":
			if dataAt < 0 {
				dataAt = at
			}
		case "moof":
			return nil, errNotQuick
		}
		at += n
	}
	// Only the usual order is changed: something, the data, and the index as the very last.
	if dataAt < 0 || moovAt < dataAt || moovAt+moovSize != size || moovSize > moovMost || dataAt > 1<<16 {
		return nil, errNotQuick
	}
	q := &quickFile{head: make([]byte, dataAt), moov: make([]byte, moovSize), from: dataAt, to: moovAt}
	if _, err := f.ReadAt(q.head, 0); err != nil {
		return nil, err
	}
	if _, err := f.ReadAt(q.moov, moovAt); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if err := moveChunks(q.moov[8:], moovSize, 0); err != nil {
		return nil, err
	}
	return q, nil
}

// moveChunks adds by to every place in the file that the tables in these boxes name.
func moveChunks(b []byte, by int64, deep int) error {
	for len(b) >= 8 {
		n := int(binary.BigEndian.Uint32(b))
		if n < 8 || n > len(b) || deep > 6 {
			return errNotQuick
		}
		in := b[8:n]
		switch string(b[4:8]) {
		case "trak", "mdia", "minf", "stbl":
			if err := moveChunks(in, by, deep+1); err != nil {
				return err
			}
		case "stco", "co64":
			wide := b[4] == 'c'
			step := 4
			if wide {
				step = 8
			}
			if len(in) < 8 || (len(in)-8)/step < int(binary.BigEndian.Uint32(in[4:])) {
				return errNotQuick
			}
			for i, count := 0, int(binary.BigEndian.Uint32(in[4:])); i < count; i++ {
				p := in[8+i*step:]
				if wide {
					binary.BigEndian.PutUint64(p, binary.BigEndian.Uint64(p)+uint64(by))
				} else if v := int64(binary.BigEndian.Uint32(p)) + by; v > math.MaxUint32 {
					return errNotQuick
				} else {
					binary.BigEndian.PutUint32(p, uint32(v))
				}
			}
		}
		b = b[n:]
	}
	return nil
}

type bytesAt []byte

func (b bytesAt) ReadAt(p []byte, at int64) (int, error) {
	if at >= int64(len(b)) {
		return 0, io.EOF
	}
	n := copy(p, b[at:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// joined reads several parts as one.
type joined struct {
	parts []io.ReaderAt
	sizes []int64
	at    int64
}

func (j *joined) Read(p []byte) (int, error) {
	at := j.at
	for i, r := range j.parts {
		if at < j.sizes[i] {
			n, err := r.ReadAt(p[:min(int64(len(p)), j.sizes[i]-at)], at)
			j.at += int64(n)
			if n > 0 {
				err = nil
			}
			return n, err
		}
		at -= j.sizes[i]
	}
	return 0, io.EOF
}

func (j *joined) Seek(off int64, from int) (int64, error) {
	switch from {
	case io.SeekCurrent:
		off += j.at
	case io.SeekEnd:
		for _, s := range j.sizes {
			off += s
		}
	}
	if off < 0 {
		return 0, errors.New("before the beginning")
	}
	j.at = off
	return off, nil
}
