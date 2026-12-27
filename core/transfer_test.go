package main

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	mrand "math/rand"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// fakeComma is an in-process stand-in for the comma: SSH with SFTP (read-only) over a
// realdata folder, and native answers to the two commands a transfer runs — the route
// listing and the batched sha256sum. A proxy in front of it can freeze a connection.
type fakeComma struct {
	t        *testing.T
	root     string // realdata
	route    string
	addr     string // the proxy's address (what the engine dials)
	lieAbout atomic.Value
	hashRuns atomic.Int32
	logins   atomic.Int32

	freezeAfter atomic.Int64 // freeze the next connection after this many bytes to the client (0 = never)
	unplugAfter atomic.Int64 // after this many bytes the comma is "unplugged": silent, and refuses new connections
	unplugged   atomic.Bool
	frozeAt     atomic.Int64 // unix nanos when a freeze began
	cutAt       atomic.Int64 // unix nanos when the client dropped the frozen connection
}

func newFakeComma(t *testing.T, route string) *fakeComma {
	t.Helper()
	fc := &fakeComma{t: t, root: t.TempDir(), route: route}
	fc.lieAbout.Store("")

	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil }}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go fc.serve(nc, cfg)
		}
	}()
	fc.addr = fc.startProxy(ln.Addr().String())

	// The engine's own client key.
	_, cpriv, _ := ed25519.GenerateKey(rand.Reader)
	blk, err := ssh.MarshalPrivateKey(cpriv, "")
	if err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(t.TempDir(), "id")
	os.WriteFile(key, pem.EncodeToMemory(blk), 0o600)
	t.Setenv("SSH_KEY", key)
	t.Setenv("CHUNKS_DIR", t.TempDir())
	t.Setenv("ROOT", t.TempDir())
	t.Setenv("COMMA_SYNC_CACHE_DIR", t.TempDir())
	t.Setenv("MIN_AGE_SECS", "120")
	t.Setenv("USE_USB", "1") // no rediscovery in the retry loop
	return fc
}

func (fc *fakeComma) hostPort() (string, int) {
	h, p, _ := net.SplitHostPort(fc.addr)
	var port int
	fmt.Sscan(p, &port)
	return h, port
}

func (fc *fakeComma) dialT() *ssh.Client {
	h, p := fc.hostPort()
	c, err := dial(h, p, 5*time.Second)
	if err != nil {
		fc.t.Fatal(err)
	}
	return c
}

// addFile writes a file on the "comma" with the given content and an mtime age.
func (fc *fakeComma) addFile(seg int, name string, data []byte, age time.Duration) string {
	rel := fmt.Sprintf("%s--%d/%s", fc.route, seg, name)
	p := filepath.Join(fc.root, rel)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		fc.t.Fatal(err)
	}
	mt := time.Now().Add(-age)
	os.Chtimes(p, mt, mt)
	return rel
}

func (fc *fakeComma) serve(nc net.Conn, cfg *ssh.ServerConfig) {
	sc, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		return
	}
	fc.logins.Add(1)
	defer sc.Close()
	go func() { // answer keepalives like OpenSSH does
		for r := range reqs {
			r.Reply(r.Type == "keepalive@openssh.com", nil)
		}
	}()
	for nch := range chans {
		ch, creqs, err := nch.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer ch.Close()
			for req := range creqs {
				switch req.Type {
				case "subsystem":
					req.Reply(true, nil)
					h := sftpFS{fc.root}
					srv := sftp.NewRequestServer(ch, sftp.Handlers{FileGet: h, FilePut: h, FileCmd: h, FileList: h})
					srv.Serve()
					return
				case "exec":
					var p struct{ Command string }
					ssh.Unmarshal(req.Payload, &p)
					req.Reply(true, nil)
					code := fc.exec(p.Command, ch, ch)
					ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(code)}))
					return
				default:
					req.Reply(false, nil)
				}
			}
		}()
	}
}

func (fc *fakeComma) exec(cmd string, in io.Reader, out io.Writer) int {
	switch {
	case strings.Contains(cmd, "sha256sum"):
		fc.hashRuns.Add(1)
		lie := fc.lieAbout.Load().(string)
		sc := bufio.NewScanner(in)
		for sc.Scan() {
			rel := strings.TrimSpace(sc.Text())
			if rel == "" {
				continue
			}
			b, err := os.ReadFile(filepath.Join(fc.root, rel))
			if err != nil {
				continue
			}
			sum := fmt.Sprintf("%x", sha256.Sum256(b))
			if rel == lie {
				sum = strings.Repeat("0", 64)
			}
			fmt.Fprintf(out, "%s  %s\n", sum, rel)
		}
		return 0
	case strings.Contains(cmd, "-printf"): // routeListScript, answered as GNU find would
		fmt.Fprintln(out, "#FAST1")
		segs, _ := filepath.Glob(filepath.Join(fc.root, fc.route+"--*"))
		for _, s := range segs {
			ents, _ := os.ReadDir(s)
			for _, e := range ents {
				fi, _ := e.Info()
				fmt.Fprintf(out, "%s/%s|%d|%d.0000000000\n", filepath.Base(s), e.Name(), fi.Size(), fi.ModTime().Unix())
			}
		}
		return 0
	}
	return 127
}

type sftpFS struct{ root string }

func (f sftpFS) local(p string) string {
	return filepath.Join(f.root, strings.TrimPrefix(path.Clean(p), "/data/media/0/realdata"))
}
func (f sftpFS) Fileread(r *sftp.Request) (io.ReaderAt, error) { return os.Open(f.local(r.Filepath)) }
func (f sftpFS) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	return nil, os.ErrPermission
}
func (f sftpFS) Filecmd(r *sftp.Request) error { return os.ErrPermission }
func (f sftpFS) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	if r.Method == "List" {
		ents, err := os.ReadDir(f.local(r.Filepath))
		if err != nil {
			return nil, err
		}
		var out listerAt
		for _, e := range ents {
			if fi, err := e.Info(); err == nil {
				out = append(out, fi)
			}
		}
		return out, nil
	}
	fi, err := os.Stat(f.local(r.Filepath))
	if err != nil {
		return nil, err
	}
	return listerAt{fi}, nil
}

type listerAt []os.FileInfo

func (l listerAt) ListAt(dst []os.FileInfo, off int64) (int, error) {
	if off >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(dst, l[off:])
	if int(off)+n >= len(l) {
		return n, io.EOF
	}
	return n, nil
}

// startProxy forwards TCP to the server. When freezeAfter is set, the next connection
// to pass that many bytes towards the client goes silent in both directions — a
// half-open WiFi link — until the client gives up on it.
func (fc *fakeComma) startProxy(upstream string) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fc.t.Fatal(err)
	}
	fc.t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if fc.unplugged.Load() {
				c.Close() // nobody home
				continue
			}
			go func() {
				up, err := net.Dial("tcp", upstream)
				if err != nil {
					c.Close()
					return
				}
				var frozen atomic.Bool
				limit := fc.freezeAfter.Swap(0)
				var sent int64
				go func() { // client -> server
					buf := make([]byte, 32<<10)
					for {
						n, err := c.Read(buf)
						if err != nil {
							if frozen.Load() {
								fc.cutAt.Store(time.Now().UnixNano())
							}
							up.Close()
							return
						}
						if !frozen.Load() {
							up.Write(buf[:n])
						}
					}
				}()
				buf := make([]byte, 32<<10)
				for { // server -> client
					n, err := up.Read(buf)
					if err != nil {
						c.Close()
						return
					}
					if u := fc.unplugAfter.Load(); u > 0 && sent+int64(n) > u {
						fc.unplugged.Store(true)
					}
					if fc.unplugged.Load() {
						frozen.Store(true)
					}
					if frozen.Load() {
						continue
					}
					if limit > 0 && sent+int64(n) > limit {
						frozen.Store(true)
						fc.frozeAt.Store(time.Now().UnixNano())
						continue
					}
					sent += int64(n)
					c.Write(buf[:n])
				}
			}()
		}
	}()
	return ln.Addr().String()
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

// assertSame fails unless every file on the comma has an identical local copy and a
// verified sidecar entry that matches it.
func (fc *fakeComma) assertSame(t *testing.T) {
	t.Helper()
	segs, _ := filepath.Glob(filepath.Join(fc.root, fc.route+"--*"))
	for _, s := range segs {
		ents, _ := os.ReadDir(s)
		for _, e := range ents {
			want, _ := os.ReadFile(filepath.Join(s, e.Name()))
			lp := filepath.Join(chunksDir(), filepath.Base(s), e.Name())
			got, err := os.ReadFile(lp)
			if err != nil || sha256.Sum256(got) != sha256.Sum256(want) {
				t.Fatalf("%s/%s differs from the comma's copy (%v)", filepath.Base(s), e.Name(), err)
			}
			if _, ok := verifiedEntry(lp); !ok {
				t.Fatalf("%s/%s has no matching verified sidecar entry", filepath.Base(s), e.Name())
			}
			if _, err := os.Stat(lp + ".part"); err == nil {
				t.Fatalf("%s.part left behind", e.Name())
			}
		}
	}
}

func pullOnce(t *testing.T, fc *fakeComma) error {
	t.Helper()
	c := fc.dialT()
	defer c.Close()
	h, p := fc.hostPort()
	return pullRoute(c, fc.route, nil, func() (*ssh.Client, error) { return dial(h, p, 5*time.Second) })
}

const testRoute = "0000beef--fakeroute1"

func TestPullCleanAndRecordsProof(t *testing.T) {
	fc := newFakeComma(t, testRoute)
	stream, pics := synth(120, newRand(3))
	fc.addFile(0, "fcamera.hevc", stream, time.Hour)
	fc.addFile(0, "qcamera.ts", randBytes(100_000), time.Hour)
	fc.addFile(1, "fcamera.hevc", randBytes(300_000), time.Hour)
	if err := pullOnce(t, fc); err != nil {
		t.Fatal(err)
	}
	fc.assertSame(t)
	e, _ := verifiedEntry(filepath.Join(chunksDir(), testRoute+"--0", "fcamera.hevc"))
	if e.Pics != pics {
		t.Fatalf("sidecar pics = %d, want %d", e.Pics, pics)
	}
	// A second run with everything proven must not ask the comma to hash anything.
	before := fc.hashRuns.Load()
	if err := pullOnce(t, fc); err != nil {
		t.Fatal(err)
	}
	if fc.hashRuns.Load() != before {
		t.Fatal("a fully verified drive was hashed again")
	}
}

func TestPullRepairsTornPart(t *testing.T) {
	fc := newFakeComma(t, testRoute)
	data := randBytes(9 << 20)
	rel := fc.addFile(0, "ecamera.hevc", data, time.Hour)
	part := filepath.Join(chunksDir(), filepath.FromSlash(rel)) + ".part"
	os.MkdirAll(filepath.Dir(part), 0o755)
	torn := append(append([]byte{}, data[:7<<20]...), make([]byte, 64<<10)...) // last 64 KB never written
	os.WriteFile(part, torn, 0o644)
	if err := pullOnce(t, fc); err != nil {
		t.Fatal(err)
	}
	fc.assertSame(t)
}

func TestPullLegacyPartialUnderFinalName(t *testing.T) {
	fc := newFakeComma(t, testRoute)
	data := randBytes(6 << 20)
	rel := fc.addFile(0, "dcamera.hevc", data, time.Hour)
	lp := filepath.Join(chunksDir(), filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(lp), 0o755)
	os.WriteFile(lp, append(append([]byte{}, data[:3<<20]...), make([]byte, 64<<10)...), 0o644)
	if err := pullOnce(t, fc); err != nil {
		t.Fatal(err)
	}
	fc.assertSame(t)
}

func TestPullCatchesFlippedByte(t *testing.T) {
	fc := newFakeComma(t, testRoute)
	data := randBytes(2 << 20)
	rel := fc.addFile(0, "fcamera.hevc", data, time.Hour)
	if err := pullOnce(t, fc); err != nil {
		t.Fatal(err)
	}
	lp := filepath.Join(chunksDir(), filepath.FromSlash(rel))
	b, _ := os.ReadFile(lp)
	b[1_000_000] ^= 0xFF
	os.WriteFile(lp, b, 0o644) // same size, new mtime
	if trustOf(lp) != chunkChanged {
		t.Fatal("a modified verified chunk should read as changed")
	}
	if err := pullOnce(t, fc); err != nil {
		t.Fatal(err)
	}
	fc.assertSame(t)
}

// A legacy chunk (no sidecar) at full size but with a flipped byte is adopted: hashed
// locally, found to differ from the comma's hash, and re-fetched.
func TestPullAdoptsLegacyChunk(t *testing.T) {
	fc := newFakeComma(t, testRoute)
	data := randBytes(1 << 20)
	rel := fc.addFile(0, "fcamera.hevc", data, time.Hour)
	lp := filepath.Join(chunksDir(), filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(lp), 0o755)
	bad := append([]byte{}, data...)
	bad[500] ^= 1
	os.WriteFile(lp, bad, 0o644)
	if err := pullOnce(t, fc); err != nil {
		t.Fatal(err)
	}
	fc.assertSame(t)
}

func TestPullHashMismatchRetriesOnceThenFails(t *testing.T) {
	fc := newFakeComma(t, testRoute)
	rel := fc.addFile(0, "fcamera.hevc", randBytes(1<<20), time.Hour)
	fc.addFile(0, "ecamera.hevc", randBytes(1<<20), time.Hour)
	fc.lieAbout.Store(rel) // the comma's hash never matches this file
	err := pullOnce(t, fc)
	if err == nil || !strings.Contains(err.Error(), errVerifyFailed.Error()) {
		t.Fatalf("want a verification failure, got %v", err)
	}
	if _, serr := os.Stat(filepath.Join(chunksDir(), filepath.FromSlash(rel))); serr == nil {
		t.Fatal("a file that failed verification twice was left in place")
	}
	// The retry loop must not keep hammering a file that is provably different.
	h, p := fc.hostPort()
	start := time.Now()
	if err := pullRouteResilient(fc.route, h, p, nil, nil); err == nil {
		t.Fatal("resilient pull succeeded on a file that never verifies")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("verification failure was retried by the reconnect loop")
	}
}

func TestPullTooFreshKeptUnverified(t *testing.T) {
	fc := newFakeComma(t, testRoute)
	rel := fc.addFile(0, "fcamera.hevc", randBytes(1<<20), 5*time.Second) // still being written
	fc.lieAbout.Store(rel)
	if err := pullOnce(t, fc); err != nil {
		t.Fatalf("a file still being recorded must not fail the drive: %v", err)
	}
	lp := filepath.Join(chunksDir(), filepath.FromSlash(rel))
	if e, matches := entryFor(lp); !matches || e.Verified {
		t.Fatalf("want an unverified entry, got %+v (matches=%v)", e, matches)
	}
	if trustOf(lp) != chunkUnverified {
		t.Fatal("an unverified chunk must be judged like a legacy one")
	}
}

func TestStallDetectedAndResumed(t *testing.T) {
	fc := newFakeComma(t, testRoute)
	t.Setenv("STALL_SECS", "2")
	fc.addFile(0, "fcamera.hevc", randBytes(8<<20), time.Hour)
	fc.freezeAfter.Store(3 << 20) // the link dies 3 MB in
	h, p := fc.hostPort()
	if err := pullRouteResilient(fc.route, h, p, nil, nil); err != nil {
		t.Fatal(err)
	}
	froze, cut := fc.frozeAt.Load(), fc.cutAt.Load()
	if froze == 0 || cut == 0 {
		t.Fatal("the freeze never happened or was never noticed")
	}
	if d := time.Duration(cut - froze); d > 3*time.Second {
		t.Fatalf("stall noticed after %v, want within STALL_SECS+1", d)
	}
	fc.assertSame(t)
}

// Damage deeper than the 4 MiB that a resume re-fetches survives into the finished file;
// the comma's hash must catch it and the file must be fetched again in full.
func TestDeepCorruptionCaughtByHash(t *testing.T) {
	fc := newFakeComma(t, testRoute)
	data := randBytes(9 << 20)
	rel := fc.addFile(0, "fcamera.hevc", data, time.Hour)
	part := filepath.Join(chunksDir(), filepath.FromSlash(rel)) + ".part"
	os.MkdirAll(filepath.Dir(part), 0o755)
	bad := append([]byte{}, data[:8<<20]...)
	bad[1<<20] ^= 0xFF // 7 MiB from the end of the partial: kept by the resume
	os.WriteFile(part, bad, 0o644)
	if err := pullOnce(t, fc); err != nil {
		t.Fatal(err)
	}
	fc.assertSame(t)
}

func TestReadbackCatchesDiskDamage(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CHUNKS_DIR", dir)
	f := remoteFile{rel: "r--0/fcamera.hevc"}
	os.MkdirAll(filepath.Join(dir, "r--0"), 0o755)
	os.WriteFile(f.lpath(), []byte("what the drive actually holds"), 0o644)
	p := checkOne(checkJob{f: f, flight: fileProof{sum: fmt.Sprintf("%x", sha256.Sum256([]byte("what was downloaded")))}, fetch: true})
	if p.err == nil {
		t.Fatal("read-back did not notice the drive holds different bytes")
	}
}

func TestParseRouteListing(t *testing.T) {
	lines := []string{
		testRoute + "--0/fcamera.hevc|100|1730000000.5",
		testRoute + "--0/rlog.zst|5|1730000000.0", // not wanted
		testRoute + "--1/qcamera.ts|7|1730000001.9",
		"other--0/fcamera.hevc|1|1",
		"garbage",
	}
	got := parseRouteListing(testRoute, lines)
	if len(got) != 2 || got[0].rel != testRoute+"--0/fcamera.hevc" || got[0].size != 100 ||
		got[0].mtime.Unix() != 1730000000 || got[1].rel != testRoute+"--1/qcamera.ts" {
		t.Fatalf("got %+v", got)
	}
}

func newRand(seed int64) *mrand.Rand { return mrand.New(mrand.NewSource(seed)) }

// The comma is unplugged partway through a drive. The retries (meant for a reboot) must
// give up once it has been gone longer than COMMA_GONE_SECS, mark it disconnected so the
// rest of the run doesn't wait on it, and leave the partial drive incomplete.
func TestUnpluggedCommaGivesUp(t *testing.T) {
	fc := newFakeComma(t, testRoute)
	t.Setenv("STALL_SECS", "1")
	t.Setenv("COMMA_GONE_SECS", "3")
	commaGone.Store(false)
	t.Cleanup(func() { commaGone.Store(false) })
	fc.addFile(0, "fcamera.hevc", randBytes(1<<20), time.Hour)
	fc.addFile(1, "fcamera.hevc", randBytes(8<<20), time.Hour)
	fc.unplugAfter.Store(4 << 20) // segment 0 arrives, segment 1 doesn't
	h, p := fc.hostPort()
	start := time.Now()
	err := pullRouteResilient(fc.route, h, p, nil, nil)
	if !errors.Is(err, errCommaGone) || !commaGone.Load() {
		t.Fatalf("want errCommaGone and the flag set, got %v (flag %v)", err, commaGone.Load())
	}
	if d := time.Since(start); d > 40*time.Second {
		t.Fatalf("took %v to give up on an unplugged comma", d)
	}
	if localRouteLooksComplete(fc.route) {
		t.Fatal("a drive cut off mid-transfer must not count as complete")
	}
	// Later drives in the run don't wait on it again.
	t0 := time.Now()
	if onDev, _ := fetchFromComma(fc.route, h, p); onDev || time.Since(t0) > time.Second {
		t.Fatalf("fetch after disconnect: onDevice=%v, took %v", onDev, time.Since(t0))
	}
}
