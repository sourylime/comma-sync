package main

import (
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

func TestCreateSSHKey(t *testing.T) {
	path := keyAt(t)
	if info := sshKeyInfo(); info.Exists || info.Usable || info.PublicKey != "" || info.Path != path {
		t.Fatalf("before: %+v", info)
	}
	if err := createSSHKey(); err != nil {
		t.Fatal(err)
	}
	info := sshKeyInfo()
	if !info.Exists || !info.Usable || !strings.HasPrefix(info.PublicKey, "ssh-ed25519 ") || !strings.HasSuffix(info.PublicKey, " comma-sync") {
		t.Fatalf("after: %+v", info)
	}
	b, _ := os.ReadFile(path)
	signer, err := ssh.ParsePrivateKey(b)
	if err != nil {
		t.Fatal(err)
	}
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(info.PublicKey))
	if err != nil || ssh.FingerprintSHA256(pub) != ssh.FingerprintSHA256(signer.PublicKey()) {
		t.Fatalf("the .pub isn't the key's: %v", err)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
			t.Errorf("private key mode %v", st.Mode().Perm())
		}
		if st, _ := os.Stat(filepath.Dir(path)); st.Mode().Perm() != 0o700 {
			t.Errorf("folder mode %v", st.Mode().Perm())
		}
	}
}

func TestCreateSSHKeyNeverOverwrites(t *testing.T) {
	for _, name := range []string{"id_ed25519", "id_ed25519.pub"} {
		path := keyAt(t)
		there := filepath.Join(filepath.Dir(path), name)
		os.MkdirAll(filepath.Dir(path), 0o700)
		if err := os.WriteFile(there, []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := createSSHKey(); err == nil {
			t.Errorf("%s: a key was made over it", name)
		}
		if b, _ := os.ReadFile(there); string(b) != "mine" {
			t.Errorf("%s was changed", name)
		}
		if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
			t.Errorf("%s: %d files", name, len(entries))
		}
	}
}

// A key made elsewhere may have no .pub beside it; the public half comes from the key.
func TestPublicKeyWithoutPubFile(t *testing.T) {
	for _, passphrase := range []string{"", "secret"} {
		t.Setenv("SSH_AUTH_SOCK", "")
		want, err := ssh.NewPublicKey(writeKey(t, passphrase).Public())
		if err != nil {
			t.Fatal(err)
		}
		info := sshKeyInfo()
		if !info.Exists || info.PublicKey != strings.TrimSpace(string(ssh.MarshalAuthorizedKey(want))) {
			t.Errorf("passphrase %q: %+v", passphrase, info)
		}
		if info.Usable != (passphrase == "") {
			t.Errorf("passphrase %q: usable %v", passphrase, info.Usable)
		}
	}
}
