package main

// This computer's SSH key: what the comma needs before it lets the app in. The apps show its public
// half and can make one, so that nobody has to open a terminal for it.

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
)

// keyInfo is what `ssh-key --json` answers. The private half is never part of it.
type keyInfo struct {
	State  string `json:"state"`            // ready, none (one can be made), or problem
	Public string `json:"public,omitempty"` // the line that goes to GitHub, if it's known
	Why    string `json:"why,omitempty"`    // the problem, in words
}

func sshKeyInfo() keyInfo {
	path := sshKeyPath()
	b, err := os.ReadFile(path)
	if err == nil {
		// The key itself says what its public half is. A .pub beside it could be another one's.
		if s, err := ssh.ParsePrivateKey(b); err == nil {
			return keyInfo{State: "ready", Public: publicLine(s.PublicKey())}
		}
	}
	// Protected by a passphrase, elsewhere, or not there: the SSH agent may hold one.
	signers, done, why := keySigners()
	defer done()
	if why == nil {
		return keyInfo{State: "ready", Public: publicLine(signers[0].PublicKey())}
	}
	if errors.Is(err, fs.ErrNotExist) {
		return keyInfo{State: "none"}
	}
	return keyInfo{State: "problem", Why: strings.TrimPrefix(why.Error(), errNoUsableKey.Error()+": ")}
}

// publicLine is a public key as GitHub takes it. The name at its end is only a note, and GitHub suggests
// it as the title: ours never says who made the key or on which computer.
func publicLine(k ssh.PublicKey) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k))) + " comma-sync"
}

// createSSHKey makes an ed25519 key without a passphrase, as `ssh-keygen -t ed25519` does when Return is
// pressed at every question. Nothing that is there already is ever written over, nor is a key made next to
// a public half without its private one, which may be kept somewhere else.
func createSSHKey() error {
	path := sshKeyPath()
	if !filepath.IsAbs(path) {
		return errors.New("it isn't known where your home folder is, so no key was made")
	}
	for _, p := range []string{path, path + ".pub"} {
		if _, err := os.Lstat(p); err == nil {
			return fmt.Errorf("%s is there already, so no key was made", p)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	block, err := ssh.MarshalPrivateKey(private, "comma-sync")
	if err != nil {
		return err
	}
	line, err := ssh.NewPublicKey(public)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := writeNew(path, pem.EncodeToMemory(block), 0o600); err != nil {
		return err
	}
	// Only for other programs: the app reads the public half from the key. So the key is good without it.
	if err := writeNew(path+".pub", []byte(publicLine(line)+"\n"), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "    the key was made, but not %s.pub: %v\n", path, err)
	}
	return nil
}

// writeNew writes a file that must not exist yet, all of it or none.
func writeNew(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func cmdSSHKey(args []string) error {
	create := false
	for _, a := range args {
		create = create || a == "--create"
	}
	if create {
		if err := createSSHKey(); err != nil {
			return err
		}
	}
	info := sshKeyInfo()
	switch {
	case jsonProgress:
		out, _ := json.Marshal(info)
		fmt.Println(string(out))
	case info.State == "ready":
		fmt.Println(info.Public)
	case info.State == "none":
		fmt.Println("There is no SSH key yet. Make one with: comma-sync ssh-key --create")
	default:
		return errors.New(info.Why)
	}
	return nil
}
