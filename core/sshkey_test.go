package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// keyAt points SSH_KEY into a folder that doesn't exist yet, with no SSH agent.
func keyAt(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), ".ssh", "id_ed25519")
	t.Setenv("SSH_KEY", path)
	t.Setenv("SSH_AUTH_SOCK", "")
	return path
}

func TestMakeSSHKey(t *testing.T) {
	path := keyAt(t)
	if got := sshKeyInfo(); got != (keyInfo{State: "none"}) {
		t.Fatalf("before: %+v", got)
	}
	_, done, err := keySigners()
	done()
	if !errors.Is(err, errNoUsableKey) || !strings.Contains(err.Error(), "Settings, Connection") || strings.Contains(err.Error(), "ssh-add") {
		t.Errorf("without a key a login says: %v", err)
	}
	must(t, createSSHKey())
	info := sshKeyInfo()
	b, err := os.ReadFile(path)
	must(t, err)
	signer, err := ssh.ParsePrivateKey(b)
	must(t, err)
	if info.State != "ready" || info.Public != publicLine(signer.PublicKey()) || !strings.HasPrefix(info.Public, "ssh-ed25519 ") {
		t.Fatalf("after: %+v", info)
	}
	pub, err := os.ReadFile(path + ".pub")
	must(t, err)
	if string(pub) != info.Public+"\n" {
		t.Errorf(".pub: %q", pub)
	}
	if runtime.GOOS != "windows" {
		for p, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
			if st, err := os.Stat(p); err != nil || st.Mode().Perm() != want {
				t.Errorf("%s: %v, want %v", p, st.Mode().Perm(), want)
			}
		}
	}
	if err := createSSHKey(); err == nil {
		t.Error("a second key was made")
	}
	if again, _ := os.ReadFile(path); string(again) != string(b) {
		t.Error("the key was changed")
	}
}

func TestMakeSSHKeyLeavesWhatIsThere(t *testing.T) {
	for _, name := range []string{"id_ed25519", "id_ed25519.pub"} {
		dir := filepath.Dir(keyAt(t))
		must(t, os.MkdirAll(dir, 0o700))
		must(t, os.WriteFile(filepath.Join(dir, name), []byte("mine"), 0o600))
		if err := createSSHKey(); err == nil {
			t.Errorf("%s: a key was made", name)
		}
		es, _ := os.ReadDir(dir)
		if b, _ := os.ReadFile(filepath.Join(dir, name)); string(b) != "mine" || len(es) != 1 {
			t.Errorf("%s: %q, %d files", name, b, len(es))
		}
	}
	t.Setenv("SSH_KEY", filepath.Join("somewhere", "id"))
	if err := createSSHKey(); err == nil {
		t.Error("a key was made in whatever folder this is")
	}
}

func TestSSHKeyOfAnyKind(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "")
	plain, err := ssh.NewPublicKey(writeKey(t, "").Public())
	must(t, err)
	// A .pub of some other key is not believed.
	must(t, os.WriteFile(sshKeyPath()+".pub", []byte("ssh-ed25519 AAAA someone@else\n"), 0o600))
	if got := sshKeyInfo(); got != (keyInfo{State: "ready", Public: publicLine(plain)}) {
		t.Errorf("an ordinary key: %+v", got)
	}
	locked := writeKey(t, "secret")
	if got := sshKeyInfo(); got.State != "problem" || !strings.Contains(got.Why, "passphrase") || got.Public != "" {
		t.Errorf("a protected key that nobody has opened: %+v", got)
	}
	serveAgent(t, locked)
	want, err := ssh.NewPublicKey(locked.Public())
	must(t, err)
	if got := sshKeyInfo(); got != (keyInfo{State: "ready", Public: publicLine(want)}) {
		t.Errorf("one the agent holds: %+v", got)
	}
	keyFile := filepath.Join(t.TempDir(), "none")
	t.Setenv("SSH_KEY", keyFile)
	if got := sshKeyInfo(); got != (keyInfo{State: "ready", Public: publicLine(want)}) {
		t.Errorf("only in the agent: %+v", got)
	}
	must(t, os.WriteFile(keyFile, []byte("not a key"), 0o600))
	t.Setenv("SSH_AUTH_SOCK", "")
	if got := sshKeyInfo(); got.State != "problem" || got.Why == "" {
		t.Errorf("a damaged one: %+v", got)
	}
}
