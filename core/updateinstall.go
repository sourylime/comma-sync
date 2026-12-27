package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// One-click updates. They are off until someone switches them on in the app; until then an
// update is only ever pointed out. Switched on, the app asks once and then calls, in turn:
//
//	update-install   downloads the release file made for this kind of installation from this
//	                 project's own release page, checks it, and gets it ready. Linux packages
//	                 are installed right here (the system asks for the password).
//	update-apply     starts update-finish from a copy outside the app, and returns
//	update-finish    waits for the app to close, puts the new version in its place, and
//	                 opens it. If that fails the old version goes back.
//
// What is trusted is the project's GitHub page: the file has to match the checksum published
// with the release and the one GitHub itself keeps of it.
var (
	releaseAPI   = "https://api.github.com"
	releaseFiles = "https://github.com"
)

// updateKind is how this copy of the app was installed, which decides the file it needs.
type updateKind struct {
	name, suffix, sums string
}

var updateKinds = []updateKind{
	{"mac", "-macOS.zip", "SHA256SUMS-macOS.txt"},
	{"appimage", ".AppImage", "SHA256SUMS-Linux.txt"},
	{"deb", ".deb", "SHA256SUMS-Linux.txt"},
	{"rpm", ".rpm", "SHA256SUMS-Linux.txt"},
	{"setup", "-setup.exe", "SHA256SUMS-Windows.txt"},
	{"msi", ".msi", "SHA256SUMS-Windows.txt"},
}

type updateArgs struct {
	app     string // the .app, or the program itself
	current string // its version
	target  string // what to replace or open again, if that isn't app
	pid     int    // the running app
}

func parseUpdateArgs(args []string) updateArgs {
	u := updateArgs{current: coreVersion}
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--app":
			u.app = args[i+1]
		case "--current":
			u.current = args[i+1]
		case "--target":
			u.target = args[i+1]
		case "--pid":
			u.pid, _ = strconv.Atoi(args[i+1])
		default:
			continue
		}
		i++
	}
	return u
}

func updateDir() string { return filepath.Join(cacheDir(), "update") }

// cmdUpdateSupport says whether this copy can update itself: {"kind":"deb"}, or why not.
func cmdUpdateSupport(u updateArgs) {
	res := map[string]string{}
	if k, _, err := installedAs(u.app); err != nil {
		res["why"] = err.Error()
	} else {
		res["kind"] = k
	}
	out, _ := json.Marshal(res)
	fmt.Println(string(out))
}

// cmdUpdateInstall downloads and checks the newest release, up to where only the swap is left.
func cmdUpdateInstall(u updateArgs) error {
	name, target, err := installedAs(u.app)
	if err != nil {
		return err
	}
	var kind updateKind
	for _, k := range updateKinds {
		if k.name == name {
			kind = k
		}
	}
	path, sum, ver, err := fetchUpdate(kind, u.current)
	if err != nil {
		return err
	}
	emit(ProgressEvent{Type: "progress", Phase: "update", Percent: 100, Message: "Installing version " + ver})
	if err := prepareUpdate(kind.name, path, target, sum, ver); err != nil {
		return err
	}
	emit(ProgressEvent{Type: "done", Phase: "update", Message: ver})
	return nil
}

// fetchUpdate downloads the newest release's file for this kind of installation and checks it.
func fetchUpdate(kind updateKind, current string) (path, sum, ver string, err error) {
	rels, err := fetchReleases(defaultRepo)
	if err != nil {
		return "", "", "", fmt.Errorf("GitHub couldn't be reached: %w", err)
	}
	rel, ver := newestRelease(rels, "", false)
	if rel == nil || !versionGreater(ver, cleanVersion(current)) {
		return "", "", "", errors.New("there is no newer version")
	}
	file, sums := rel.asset(func(n string) bool { return strings.HasSuffix(n, kind.suffix) }), rel.asset(func(n string) bool { return n == kind.sums })
	if file == nil || sums == nil {
		return "", "", "", fmt.Errorf("version %s has no file for this kind of installation", ver)
	}
	dir := updateDir()
	if err := os.RemoveAll(dir); err != nil {
		return "", "", "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", "", err
	}
	if err := enoughSpace(dir, file.Size*4, "for the update"); err != nil {
		return "", "", "", err
	}
	logf("==> Downloading Comma Sync %s", ver)
	var list bytes.Buffer
	if err := downloadAsset(rel, sums, &list, 1<<20, nil); err != nil {
		return "", "", "", fmt.Errorf("the checksums couldn't be downloaded: %w", err)
	}
	want := checksumOf(list.String(), file.Name)
	if want == "" {
		return "", "", "", errors.New("the release has no checksum for its file")
	}
	path = filepath.Join(dir, filepath.Base(file.Name))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", "", "", err
	}
	hash := sha256.New()
	err = downloadAsset(rel, file, io.MultiWriter(f, hash), file.Size, func(pct float64) {
		emit(ProgressEvent{Type: "progress", Phase: "update", Percent: pct, Message: "Downloading version " + ver})
	})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", "", "", fmt.Errorf("the download didn't finish: %w", err)
	}
	got := hex.EncodeToString(hash.Sum(nil))
	if got != want || (file.Digest != "" && file.Digest != "sha256:"+got) {
		return "", "", "", errors.New("the downloaded file isn't the one that was published, so it wasn't used")
	}
	return path, got, ver, nil
}

// newestRelease is the newest published release whose tag starts with prefix.
func newestRelease(rels []ghRelease, prefix string, prereleases bool) (*ghRelease, string) {
	var best *ghRelease
	ver := ""
	for i, r := range rels {
		if r.Draft || (r.Prerelease && !prereleases) || !strings.HasPrefix(r.TagName, prefix) {
			continue
		}
		if v := cleanVersion(strings.TrimPrefix(r.TagName, prefix)); ver == "" || versionGreater(v, ver) {
			best, ver = &rels[i], v
		}
	}
	return best, ver
}

func (r *ghRelease) asset(is func(string) bool) *ghAsset {
	for i := range r.Assets {
		if is(r.Assets[i].Name) {
			return &r.Assets[i]
		}
	}
	return nil
}

// checksumOf finds a file in the lines sha256sum writes.
func checksumOf(list, name string) string {
	for _, l := range strings.Split(list, "\n") {
		f := strings.Fields(l)
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name && len(f[0]) == 64 {
			return strings.ToLower(f[0])
		}
	}
	return ""
}

// downloadAsset fetches a file of this project's own release. GitHub hands downloads on to
// its storage; nowhere else is followed.
func downloadAsset(r *ghRelease, a *ghAsset, w io.Writer, limit int64, progress func(float64)) error {
	from := releaseFiles + "/" + defaultRepo + "/releases/download/" + url.PathEscape(r.TagName) + "/"
	if !strings.HasPrefix(a.URL, from) {
		return errors.New("it isn't on the project's own page")
	}
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		h := req.URL.Hostname()
		if len(via) > 5 || req.URL.Scheme != "https" || !(h == "github.com" || strings.HasSuffix(h, ".githubusercontent.com")) {
			return errors.New("the download leads somewhere else")
		}
		return nil
	}}
	// Given up only when nothing arrives for a while: a slow connection is fine.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	const patience = 45 * time.Second
	idle := time.AfterFunc(patience, cancel)
	defer idle.Stop()
	req, err := http.NewRequestWithContext(ctx, "GET", a.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "comma-sync")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub answered %d", resp.StatusCode)
	}
	var n int64
	buf := make([]byte, 256<<10)
	for {
		k, err := resp.Body.Read(buf)
		if k > 0 {
			idle.Reset(patience)
			if n += int64(k); n > limit {
				return errors.New("it is bigger than it should be")
			}
			if _, werr := w.Write(buf[:k]); werr != nil {
				return werr
			}
			if progress != nil && a.Size > 0 {
				progress(min(99, float64(n)/float64(a.Size)*100))
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if a.Size > 0 && n != a.Size {
		return errors.New("it stopped early")
	}
	return nil
}

// helperName mustn't say install, setup, update or patch: Windows takes a program called that
// for an installer, and won't start it without an administrator.
const helperName = "comma-sync-helper"

// cmdUpdateApply hands over to a copy of this program that outlives the app, and that isn't
// among the files being replaced.
func cmdUpdateApply(u updateArgs) error {
	name, target, err := installedAs(u.app)
	if err != nil {
		return err
	}
	me, err := os.Executable()
	if err != nil {
		return err
	}
	helper := filepath.Join(updateDir(), helperName)
	if runtime.GOOS == "windows" {
		helper += ".exe"
	}
	if err := copyFile(me, helper, 0o700); err != nil {
		return err
	}
	cmd := exec.Command(helper, "update-finish", "--app", name, "--target", target, "--pid", strconv.Itoa(u.pid))
	cmd.Dir = updateDir()
	detach(cmd)
	return cmd.Start()
}

func copyFile(from, to string, mode os.FileMode) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	os.Remove(to)
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// cmdUpdateFinish runs on its own, after the app has closed. Nobody is watching any more:
// whatever happens, the app opens again, and sees by its own version how it went.
func cmdUpdateFinish(u updateArgs) error {
	if !waitForExit(u.pid, 90*time.Second) {
		return errors.New("the app is still open")
	}
	err := finishUpdate(u.app, u.target)
	if runtime.GOOS != "windows" { // there the installer is still reading from it
		os.RemoveAll(updateDir())
	}
	return err
}

// sweepUpdate removes what a finished or abandoned update left behind.
func sweepUpdate() {
	if fi, err := os.Stat(updateDir()); err == nil && time.Since(fi.ModTime()) > time.Hour {
		os.RemoveAll(updateDir())
	}
}

func unwritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".comma-sync-*")
	if err != nil {
		return true
	}
	f.Close()
	os.Remove(f.Name())
	return false
}

func errNotWritable(app string) error {
	return fmt.Errorf("your account isn't allowed to change %s, where the app is", filepath.Dir(app))
}

// said is what a program printed, for an error message.
func said(out []byte, err error) error {
	s := strings.TrimSpace(string(out))
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[i+1:])
	}
	if s == "" {
		return err
	}
	return errors.New(s)
}
