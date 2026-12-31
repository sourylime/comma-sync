package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

func installedAs(app string) (kind, target string, err error) {
	switch {
	case strings.Contains(app, "/AppTranslocation/"):
		return "", "", errors.New("macOS runs a freshly downloaded app from a hidden place until it's moved: drag Comma Sync into Applications first")
	case !strings.HasSuffix(app, ".app") || !fileExists(filepath.Join(app, "Contents/Info.plist")):
		return "", "", errors.New("the app couldn't be found")
	}
	if unwritable(filepath.Dir(app)) {
		if strings.HasPrefix(app, "/Volumes/") {
			return "", "", errors.New("the app runs from the disk image it came in: drag Comma Sync into Applications first")
		}
		return "", "", errNotWritable(app)
	}
	return "mac", app, nil
}

// nextTo is where the new version waits, in the same folder: moving it into place is then
// one step that can't stop halfway.
func nextTo(app string) string {
	return filepath.Join(filepath.Dir(app), "."+strings.TrimSuffix(filepath.Base(app), ".app")+" update.app")
}

func plistValue(app, key string) string {
	out, _ := exec.Command("/usr/bin/plutil", "-extract", key, "raw", "-o", "-", filepath.Join(app, "Contents/Info.plist")).Output()
	return strings.TrimSpace(string(out))
}

var teamRe = regexp.MustCompile(`(?m)^TeamIdentifier=([A-Z0-9]{10})$`)

// teamOf is the Apple developer team an app is signed by, if any.
func teamOf(app string) string {
	out, _ := exec.Command("/usr/bin/codesign", "-dv", app).CombinedOutput()
	if m := teamRe.FindSubmatch(out); m != nil {
		return string(m[1])
	}
	return ""
}

func checkSigned(app string) error {
	if exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", app).Run() != nil {
		return errors.New("the new version is damaged")
	}
	return nil
}

func prepareUpdate(_, file, app, _, ver string) error {
	dir := filepath.Join(filepath.Dir(file), "unpacked")
	if out, err := exec.Command("/usr/bin/ditto", "-x", "-k", file, dir).CombinedOutput(); err != nil {
		return fmt.Errorf("the update couldn't be unpacked: %w", said(out, err))
	}
	found, _ := filepath.Glob(filepath.Join(dir, "*.app"))
	if len(found) != 1 {
		return errors.New("the update doesn't hold the app")
	}
	fresh := found[0]
	if id := plistValue(app, "CFBundleIdentifier"); id == "" || plistValue(fresh, "CFBundleIdentifier") != id {
		return errors.New("the update is for another app")
	}
	if v := plistValue(fresh, "CFBundleShortVersionString"); v != ver {
		return fmt.Errorf("the update says it is version %q", v)
	}
	if err := checkSigned(fresh); err != nil {
		return err
	}
	if t := teamOf(app); t != "" && teamOf(fresh) != t {
		return errors.New("the update is signed by someone else")
	}
	next := nextTo(app)
	if err := os.RemoveAll(next); err != nil {
		return err
	}
	if out, err := exec.Command("/usr/bin/ditto", fresh, next).CombinedOutput(); err != nil {
		os.RemoveAll(next)
		return fmt.Errorf("the new version couldn't be put next to the old one in %s: %w", filepath.Dir(app), said(out, err))
	}
	return checkSigned(next)
}

func finishUpdate(_, app string) error {
	next, old := nextTo(app), filepath.Join(updateDir(), "old.app")
	// The old version steps aside in the same folder too, and only goes once the new one is in.
	aside := strings.TrimSuffix(next, " update.app") + " old.app"
	os.RemoveAll(old)
	os.RemoveAll(aside)
	err := os.Rename(app, aside)
	if err == nil {
		if err = os.Rename(next, app); err == nil {
			err = checkSigned(app)
		}
		if err != nil {
			os.RemoveAll(app)
			if back := os.Rename(aside, app); back != nil {
				err = errors.Join(err, back)
			}
		}
	}
	os.RemoveAll(aside)
	os.RemoveAll(next)
	if oerr := exec.Command("/usr/bin/open", app).Run(); err == nil {
		err = oerr
	}
	return err
}
