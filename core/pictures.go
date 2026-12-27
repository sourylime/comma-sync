package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
)

// `pictures <folder> <drive>=<name>...` makes a small still of drives that are only on the
// comma, as <folder>/<name>.jpg, for the apps' list. The comma keeps a small copy of the road
// camera beside each minute of footage (qcamera.ts). A piece of about 200 KB out of that holds
// a whole picture, so nothing else is read. A line {"type":"picture","message":"<name>"} says
// that one is there.

const pictureBytes = 200 << 10

func cmdPictures(dir string, wanted []string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	names := map[string]string{} // drive: what to call its picture
	var order []string
	for _, w := range wanted {
		route, name, ok := strings.Cut(w, "=")
		if !ok || !safeRouteRe.MatchString(route) || name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
			return fmt.Errorf("not a drive: %s", w)
		}
		names[route] = name
		order = append(order, route)
	}
	host, port, cleanup, err := target()
	if err != nil {
		return err
	}
	defer cleanup()
	c, err := dial(host, port, 12*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	sc, err := sftp.NewClient(c)
	if err != nil {
		return err
	}
	defer sc.Close()
	entries, err := sc.ReadDir(remotePath)
	if err != nil {
		return err
	}
	first := map[string]int{} // the earliest minute there still is of each drive
	for _, e := range entries {
		if m := segRe.FindStringSubmatch(e.Name()); m != nil && names[m[1]] != "" {
			n, _ := strconv.Atoi(m[2])
			if was, ok := first[m[1]]; !ok || n < was {
				first[m[1]] = n
			}
		}
	}

	// The comma is asked for one piece at a time; this computer makes the pictures meanwhile.
	var wg sync.WaitGroup
	var say sync.Mutex
	slots := make(chan struct{}, 2)
	for _, route := range order {
		n, ok := first[route]
		if !ok {
			continue
		}
		pieces, err := pictureSource(sc, path.Join(remotePath, fmt.Sprintf("%s--%d", route, n), "qcamera.ts"))
		if err != nil {
			continue // this one just has no picture
		}
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			for _, piece := range pieces {
				if makePicture(piece, filepath.Join(dir, names[route]+".jpg")) == nil {
					line, _ := json.Marshal(ProgressEvent{Type: "picture", Message: names[route]})
					say.Lock()
					fmt.Println(string(line))
					say.Unlock()
					return
				}
			}
		})
	}
	wg.Wait()
	return nil
}

// pictureSource reads a piece from a third of the way in, 20 seconds after the start of a full
// minute, as the pictures of finished drives are. The first piece comes too when the file is
// so short that the other may hold no whole picture.
func pictureSource(sc *sftp.Client, file string) ([][]byte, error) {
	f, err := sc.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	read := func(at int64) ([]byte, error) {
		b := make([]byte, min(pictureBytes, fi.Size()-at))
		n, err := f.ReadAt(b, at)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		return b[:n], nil
	}
	var out [][]byte
	at := fi.Size() / 3
	if at > 0 {
		b, err := read(at)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	if fi.Size() < 4*pictureBytes {
		b, err := read(0)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

func makePicture(ts []byte, to string) error {
	part := strings.TrimSuffix(to, ".jpg") + ".part.jpg"
	defer os.Remove(part)
	// Only whole pictures: the ones that build on others, cut off here, would come out grey.
	cmd := exec.Command("ffmpeg", "-y", "-v", "error", "-skip_frame", "nokey", "-f", "mpegts", "-i", "pipe:0",
		"-frames:v", "1", "-vf", "scale=192:-2", "-q:v", "4", part)
	cmd.Stdin = bytes.NewReader(ts)
	if err := cmd.Run(); err != nil {
		return err
	}
	if fi, err := os.Stat(part); err != nil || fi.Size() == 0 {
		return errors.New("no picture in it")
	}
	return os.Rename(part, to)
}
