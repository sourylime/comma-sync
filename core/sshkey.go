package main

// This computer's SSH key: the one thing the comma needs before it lets the app in. The
// apps show it and can make it, so that nobody has to open a terminal for it.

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

// keyInfo is what `ssh-key` answers.
type keyInfo struct {
	Usable    bool   `json:"usable"`    // there is a key a login can be signed with (the file or the SSH agent)
	Exists    bool   `json:"exists"`    // the key file is there
	Path      string `json:"path"`      // where it is, or would be made
	PublicKey string `json:"publicKey"` // its public half, the line that goes to GitHub ("" = not known)
}

func sshKeyInfo() keyInfo {
	info := keyInfo{Path: sshKeyPath()}
	_, err := os.Stat(info.Path)
	info.Exists = err == nil
	info.PublicKey = publicKeyLine(info.Path)
	_, done, err := keySigners()
	done()
	info.Usable = err == nil
	return info
}

// publicKeyLine is the public half of the key at path, as one authorized_keys line: from
// the .pub next to it, else from the key itself (which also works for most keys protected
// by a passphrase).
func publicKeyLine(path string) string {
	if b, err := os.ReadFile(path + ".pub"); err == nil {
		if _, _, _, _, err := ssh.ParseAuthorizedKey(b); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var pub ssh.PublicKey
	if s, err := ssh.ParsePrivateKey(b); err == nil {
		pub = s.PublicKey()
	} else {
		var pp *ssh.PassphraseMissingError
		if errors.As(err, &pp) {
			pub = pp.PublicKey
		}
	}
	if pub == nil {
		return ""
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
}

// createSSHKey makes an ed25519 key without a passphrase, as `ssh-keygen -t ed25519` does
// when Return is pressed at every question. A key that is already there is never touched,
// and neither is a lone .pub, which may belong to a key kept somewhere else.
func createSSHKey() error {
	path := sshKeyPath()
	for _, p := range []string{path, path + ".pub"} {
		if _, err := os.Lstat(p); err == nil {
			return fmt.Errorf("%s is already there, so no key was made", p)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	// No comment with a user or computer name: this line is uploaded to GitHub.
	block, err := ssh.MarshalPrivateKey(priv, "comma-sync")
	if err != nil {
		return err
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := writeNew(path, pem.EncodeToMemory(block), 0o600); err != nil {
		return err
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))) + " comma-sync\n"
	return writeNew(path+".pub", []byte(line), 0o644)
}

// writeNew writes a file that must not exist yet.
func writeNew(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

func cmdSSHKey(create bool) error {
	if create {
		if err := createSSHKey(); err != nil {
			return err
		}
	}
	info := sshKeyInfo()
	if jsonProgress {
		out, _ := json.Marshal(info)
		fmt.Println(string(out))
		return nil
	}
	switch {
	case info.PublicKey != "":
		fmt.Println(info.PublicKey)
	case info.Usable:
		fmt.Println("The SSH agent holds a key, and there is no key file at " + info.Path)
	default:
		fmt.Println("No SSH key yet. Make one with: comma-sync ssh-key --create")
	}
	return nil
}
