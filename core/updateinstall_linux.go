package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func installedAs(app string) (kind, target string, err error) {
	if img := os.Getenv("APPIMAGE"); img != "" && fileExists(img) {
		if unwritable(filepath.Dir(img)) {
			return "", "", errNotWritable(img)
		}
		return "appimage", img, nil
	}
	if app == "" || !fileExists(app) {
		return "", "", errors.New("the app couldn't be found")
	}
	if _, err := exec.LookPath("pkexec"); err != nil {
		return "", "", errors.New("installing a package from here needs pkexec, which this computer doesn't have")
	}
	if exec.Command("dpkg-query", "-S", app).Run() == nil {
		return "deb", app, nil
	}
	if exec.Command("rpm", "-qf", app).Run() == nil {
		return "rpm", app, nil
	}
	return "", "", errors.New("this copy wasn't installed from one of the release files")
}

// What runs as the administrator, for a package. The file is copied to where only the
// administrator can change it and checked there, so that what was checked is what's installed.
const installScript = `set -e
d=$(mktemp -d); trap 'rm -rf "$d"' EXIT
cp -- "$1" "$d/package.$3"
echo "$2  $d/package.$3" | sha256sum -c - >/dev/null
export DEBIAN_FRONTEND=noninteractive
if [ "$3" = deb ]; then
  chmod 755 "$d"; chmod 644 "$d/package.deb"
  if command -v apt-get >/dev/null; then apt-get install -y "$d/package.deb"; else dpkg -i "$d/package.deb"; fi
elif command -v dnf >/dev/null; then dnf install -y "$d/package.rpm"
elif command -v zypper >/dev/null; then zypper --non-interactive install --allow-unsigned-rpm "$d/package.rpm"
else rpm -U "$d/package.rpm"; fi`

func prepareUpdate(kind, file, target, sum, _ string) error {
	if kind == "appimage" {
		mode := os.FileMode(0o755)
		if fi, err := os.Stat(target); err == nil {
			mode = fi.Mode().Perm() | 0o100
		}
		next := filepath.Join(filepath.Dir(target), "."+filepath.Base(target)+".new")
		if err := copyFile(file, next, mode); err != nil {
			os.Remove(next)
			return err
		}
		return os.Rename(next, target) // the running app keeps the old file open
	}
	cmd := exec.Command("pkexec", "/bin/sh", "-c", installScript, "sh", file, sum, kind)
	cmd.Env = plainEnv()
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if errors.As(err, &ee) && (ee.ExitCode() == 126 || ee.ExitCode() == 127) {
		return errors.New("the password wasn't given, so nothing was installed")
	}
	if err != nil {
		return fmt.Errorf("the package couldn't be installed: %w", said(out, err))
	}
	return nil
}

// plainEnv is the environment without what a running AppImage put into it.
func plainEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "APPIMAGE", "APPDIR", "ARGV0", "OWD", "LD_LIBRARY_PATH", "PYTHONHOME", "PYTHONPATH", "GDK_PIXBUF_MODULE_FILE",
			"GIO_EXTRA_MODULES", "GSETTINGS_SCHEMA_DIR", "GTK_PATH", "GTK_EXE_PREFIX", "GTK_DATA_PREFIX", "GTK_IM_MODULE_FILE":
			continue
		}
		env = append(env, kv)
	}
	return env
}

// finishUpdate: the new version is already in place, so it only has to open.
func finishUpdate(_, target string) error {
	cmd := exec.Command(target)
	cmd.Env = plainEnv()
	cmd.Dir, _ = os.UserHomeDir()
	detach(cmd)
	return cmd.Start()
}
