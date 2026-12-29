package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

func sshKeyPath() string {
	if k := os.Getenv("SSH_KEY"); k != "" {
		return k
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".ssh", "id_ed25519")
}

// errNoUsableKey: there is no key this program can sign with — the key file is missing
// or protected by a passphrase, and the SSH agent doesn't hold it either.
var errNoUsableKey = errors.New("no usable SSH key")

// keySigners gathers every key the login can be offered: the key file when it can be
// read without a passphrase, plus whatever the SSH agent holds.
//
// A key protected by a passphrase cannot be opened here — there is nobody to type it.
// That used to fail every login, and with it discovery, so the app said the comma was
// offline while `ssh` in Terminal (which asks the agent) logged straight in. The agent is
// how Terminal does it, and macOS gives every app the same one (SSH_AUTH_SOCK). After a
// restart the agent starts empty; with the passphrase saved in the keychain
// (UseKeychain), `ssh-add --apple-load-keychain` loads it without asking, so that is
// tried once when nothing else is usable.
func keySigners() ([]ssh.Signer, func(), error) {
	s, _, done, err := keySignersWithFile()
	return s, done, err
}

// keySignersWithFile is keySigners plus which signer came from the key file (nil when it
// couldn't be opened here).
func keySignersWithFile() ([]ssh.Signer, ssh.Signer, func(), error) {
	var signers []ssh.Signer
	var fileSigner ssh.Signer
	var fileErr error
	if b, err := os.ReadFile(sshKeyPath()); err != nil {
		fileErr = fmt.Errorf("reading %s: %w", sshKeyPath(), err)
	} else if s, err := ssh.ParsePrivateKey(b); err != nil {
		var pp *ssh.PassphraseMissingError
		if errors.As(err, &pp) {
			fileErr = fmt.Errorf("%s is protected by a passphrase", sshKeyPath())
		} else {
			fileErr = fmt.Errorf("parsing %s: %w", sshKeyPath(), err)
		}
	} else {
		signers = append(signers, s)
		fileSigner = s
	}

	done := func() {}
	if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" {
		fromAgent := func() ([]ssh.Signer, net.Conn) {
			conn, err := net.DialTimeout("unix", sock, 2*time.Second)
			if err != nil {
				return nil, nil
			}
			s, err := agent.NewClient(conn).Signers()
			if err != nil || len(s) == 0 {
				conn.Close()
				return nil, nil
			}
			return s, conn
		}
		s, conn := fromAgent()
		if len(s) == 0 && len(signers) == 0 && runtime.GOOS == "darwin" {
			keychainLoader()
			s, conn = fromAgent()
		}
		if conn != nil {
			signers = append(signers, s...)
			done = func() { conn.Close() } // the agent signs during the handshake
		}
	}
	if len(signers) == 0 {
		if errors.Is(fileErr, fs.ErrNotExist) {
			return nil, nil, done, fmt.Errorf("%w: there is no %s yet — make one under Settings, Connection (or run `comma-sync ssh-key --create`)",
				errNoUsableKey, sshKeyPath())
		}
		if fileErr == nil {
			fileErr = errors.New("no key found")
		}
		return nil, nil, done, fmt.Errorf("%w: %v, and the SSH agent doesn't hold it — run `ssh-add --apple-use-keychain %s` once in Terminal",
			errNoUsableKey, fileErr, sshKeyPath())
	}
	return signers, fileSigner, done, nil
}

// loadKeychainKeys asks macOS to load the keys whose passphrases are saved in the
// keychain into the agent — what `ssh` itself does on first use with UseKeychain.
// (A variable so tests never reach the real keychain.)
var (
	keychainLoader   = loadKeychainKeys
	loadKeychainOnce sync.Once
)

func loadKeychainKeys() {
	loadKeychainOnce.Do(func() {
		cmd := exec.Command("/usr/bin/ssh-add", "--apple-load-keychain")
		if err := cmd.Start(); err != nil {
			return
		}
		done := make(chan struct{})
		go func() { cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			cmd.Process.Kill()
		}
	})
}

// dial opens an SSH connection to an address believed to be the comma (the cached or
// configured address, its mDNS name, or one already confirmed this run).
func dial(host string, port int, timeout time.Duration) (*ssh.Client, error) {
	return dialAs(host, port, timeout, false)
}

// dialAs opens an SSH connection. scan marks a host found by sweeping the network: it
// could be anyone's machine, so it is offered only the comma's key, never the rest of
// what the SSH agent holds (GitHub, work…) — every key offered is an identifier handed
// to a stranger.
//
// Which key is the comma's: the one it accepted last time (remembered per Mac), else the
// key file (SSH_KEY, ~/.ssh/id_ed25519) or its .pub. Only before any of those is known —
// the very first discovery — is everything offered. An address believed to be the comma
// that turns the chosen key down is retried once with every key, so a comma whose
// authorized key changed still connects.
//
// Host keys are not enforced: the comma's changes on every reinstall, and refusing it
// would lock you out. It is remembered, and a change is reported (see rememberComma).
func dialAs(host string, port int, timeout time.Duration, scan bool) (*ssh.Client, error) {
	if c := takeVerified(host, port); c != nil {
		return c, nil
	}
	signers, fileSigner, done, err := keySignersWithFile()
	defer done()
	if err != nil {
		return nil, err
	}
	pick, restricted := preferredSigners(signers, fileSigner)
	c, err := dialSigners(host, port, timeout, pick, scan)
	if err != nil && restricted && !scan && isAuthFailure(err) && len(pick) < len(signers) {
		c, err = dialSigners(host, port, timeout, signers, scan)
	}
	return c, err
}

func isAuthFailure(err error) bool {
	return err != nil && strings.Contains(err.Error(), "unable to authenticate")
}

// connInfo is what one connection learned during its handshake: which of our keys the
// comma accepted, and the host key it presented.
type connInfo struct{ keyFP, hostFP, addr string }

var connInfos sync.Map // *ssh.Client -> connInfo

// errRefusedLately stops a login to a scanned host that has just turned this computer down.
var errRefusedLately = errors.New("it turned this computer's key down a few minutes ago, so it wasn't asked again yet")

// Hosts found by a sweep that refused our key are left alone for refusedFor. Many machines
// block a computer after about five failed logins in ten minutes, and scanning a few times
// in a row would get there. They are known by their SSH host key, which they present before
// any login, so a different machine at the same address is still asked. It is kept short
// because one of them may be the comma, about to be given this computer's key.
const (
	refusedFor       = 3 * time.Minute
	refusedCacheName = "refused-logins.json" // host key fingerprint -> Unix time
)

var refusedMu sync.Mutex

func refusedLately(hostFP string) bool {
	refusedMu.Lock()
	defer refusedMu.Unlock()
	m := map[string]int64{}
	readCacheJSON(refusedCacheName, &m)
	ago := time.Since(time.Unix(m[hostFP], 0))
	return ago >= 0 && ago < refusedFor
}

func noteRefused(hostFP string) {
	refusedMu.Lock()
	defer refusedMu.Unlock()
	m := map[string]int64{}
	readCacheJSON(refusedCacheName, &m)
	for fp, at := range m {
		if time.Since(time.Unix(at, 0)) > refusedFor {
			delete(m, fp)
		}
	}
	m[hostFP] = time.Now().Unix()
	writeCacheJSON(refusedCacheName, m)
}

func hostAddr(host string, port int) string { return net.JoinHostPort(host, fmt.Sprint(port)) }

// signWait is how long signing with a key may take: the agent can ask for a fingerprint or a
// click first.
const signWait = time.Minute

// dialSigners gives the connection timeout, and then the login after it timeout as well.
// ssh.Dial leaves the login unlimited, so one device on the network that accepts a connection
// and never says a word used to hold everything up.
func dialSigners(host string, port int, timeout time.Duration, signers []ssh.Signer, scan bool) (*ssh.Client, error) {
	addr := hostAddr(host, port)
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, err
	}
	conn.SetDeadline(time.Now().Add(timeout))
	var mu sync.Mutex
	info := connInfo{addr: addr}
	wrapped := make([]ssh.Signer, len(signers))
	for i, s := range signers {
		fp := ssh.FingerprintSHA256(s.PublicKey())
		wrapped[i] = recordingSigner(s, func() {
			mu.Lock()
			info.keyFP = fp
			mu.Unlock()
			conn.SetDeadline(time.Now().Add(signWait + timeout))
		})
	}
	cfg := &ssh.ClientConfig{
		User: remoteUser,
		// ONE publickey method offering every key: the client tries each method type
		// only once, so separate methods for the file and the agent would skip one.
		Auth: []ssh.AuthMethod{ssh.PublicKeys(wrapped...)},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			mu.Lock()
			info.hostFP = ssh.FingerprintSHA256(key)
			mu.Unlock()
			if scan && refusedLately(ssh.FingerprintSHA256(key)) {
				return errRefusedLately
			}
			return nil
		},
	}
	sc, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err == nil {
		conn.SetDeadline(time.Time{}) // from here on, linkMonitor watches the transfers
		c := ssh.NewClient(sc, chans, reqs)
		mu.Lock()
		connInfos.Store(c, info)
		mu.Unlock()
		return c, nil
	}
	conn.Close()
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return nil, fmt.Errorf("it took the connection but never answered (%w)", os.ErrDeadlineExceeded)
	}
	if scan && isAuthFailure(err) {
		mu.Lock()
		fp := info.hostFP
		mu.Unlock()
		noteRefused(fp)
	}
	return nil, err
}

// recordingSigner wraps a key so the handshake reveals which one the server accepted:
// a key is only asked to sign after the server has said it will take it. The wrapper
// keeps the algorithm-choosing interfaces RSA keys need (rsa-sha2-256/512).
func recordingSigner(s ssh.Signer, mark func()) ssh.Signer {
	if ms, ok := s.(ssh.MultiAlgorithmSigner); ok {
		return &recMulti{ms, mark}
	}
	if as, ok := s.(ssh.AlgorithmSigner); ok {
		return &recAlg{as, mark}
	}
	return &recPlain{s, mark}
}

type recPlain struct {
	ssh.Signer
	mark func()
}

func (r *recPlain) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	r.mark()
	return r.Signer.Sign(rand, data)
}

type recAlg struct {
	ssh.AlgorithmSigner
	mark func()
}

func (r *recAlg) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	r.mark()
	return r.AlgorithmSigner.Sign(rand, data)
}
func (r *recAlg) SignWithAlgorithm(rand io.Reader, data []byte, alg string) (*ssh.Signature, error) {
	r.mark()
	return r.AlgorithmSigner.SignWithAlgorithm(rand, data, alg)
}

type recMulti struct {
	ssh.MultiAlgorithmSigner
	mark func()
}

func (r *recMulti) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	r.mark()
	return r.MultiAlgorithmSigner.Sign(rand, data)
}
func (r *recMulti) SignWithAlgorithm(rand io.Reader, data []byte, alg string) (*ssh.Signature, error) {
	r.mark()
	return r.MultiAlgorithmSigner.SignWithAlgorithm(rand, data, alg)
}

// preferredSigners narrows the keys to the comma's own when it can tell which that is.
func preferredSigners(all []ssh.Signer, fileSigner ssh.Signer) ([]ssh.Signer, bool) {
	match := func(fp string) []ssh.Signer {
		for _, s := range all {
			if ssh.FingerprintSHA256(s.PublicKey()) == fp {
				return []ssh.Signer{s}
			}
		}
		return nil
	}
	if fp := loadCommaMemory().KeyFP; fp != "" {
		if m := match(fp); m != nil {
			return m, true
		}
	}
	if fileSigner != nil {
		return []ssh.Signer{fileSigner}, true
	}
	if b, err := os.ReadFile(sshKeyPath() + ".pub"); err == nil {
		if pub, _, _, _, err := ssh.ParseAuthorizedKey(b); err == nil {
			if m := match(ssh.FingerprintSHA256(pub)); m != nil {
				return m, true
			}
		}
	}
	return all, false
}

// What this Mac remembers about the comma between runs (in its cache folder, never the
// footage drive): the key it accepted, its host key and device id, and the networks it
// has been found on (searched first next time).
type commaMemory struct {
	KeyFP    string   `json:"keyFP,omitempty"`
	HostFP   string   `json:"hostFP,omitempty"`
	DongleID string   `json:"dongleId,omitempty"`
	Nets     []string `json:"nets,omitempty"`
}

const commaMemoryName = "comma.json"

var commaMemMu sync.Mutex

func loadCommaMemory() commaMemory {
	commaMemMu.Lock()
	defer commaMemMu.Unlock()
	var m commaMemory
	readCacheJSON(commaMemoryName, &m)
	return m
}

// rememberComma records what a confirmed comma connection learned, and says so when the
// comma's host key changed (normal after a reinstall; a different device otherwise).
func rememberComma(c *ssh.Client) {
	v, ok := connInfos.Load(c)
	if !ok {
		return
	}
	info := v.(connInfo)
	dongle := ""
	if out, err := runCmd(c, "cat /data/params/d/DongleId 2>/dev/null"); err == nil {
		dongle = strings.TrimSpace(out)
		if len(dongle) > 64 || strings.ContainsAny(dongle, " \n/") {
			dongle = ""
		}
	}
	commaMemMu.Lock()
	defer commaMemMu.Unlock()
	var m commaMemory
	readCacheJSON(commaMemoryName, &m)
	before := m
	if info.hostFP != "" && m.HostFP != "" && info.hostFP != m.HostFP {
		if dongle != "" && dongle == m.DongleID {
			logf("      note: the comma's SSH host key changed since last time (it was reinstalled) — remembering the new one")
		} else {
			logf("      note: this isn't the same comma as last time (its host key and device id changed) — remembering this one")
		}
	}
	if info.keyFP != "" {
		m.KeyFP = info.keyFP
	}
	if info.hostFP != "" {
		m.HostFP = info.hostFP
	}
	if dongle != "" {
		m.DongleID = dongle
	}
	if tcp, ok := c.RemoteAddr().(*net.TCPAddr); ok {
		if ip4 := tcp.IP.To4(); ip4 != nil && ip4.IsPrivate() {
			n := (&net.IPNet{IP: ip4.Mask(net.CIDRMask(24, 32)), Mask: net.CIDRMask(24, 32)}).String()
			if !slices.Contains(m.Nets, n) {
				m.Nets = append([]string{n}, m.Nets...)
				if len(m.Nets) > 8 {
					m.Nets = m.Nets[:8]
				}
			}
		}
	}
	if m.KeyFP != before.KeyFP || m.HostFP != before.HostFP || m.DongleID != before.DongleID ||
		!slices.Equal(m.Nets, before.Nets) {
		writeCacheJSON(commaMemoryName, m)
	}
}

// Finding the comma confirms it by logging in and checking for openpilot. That used to be
// thrown away, after which the caller logged in again from scratch: two full SSH
// handshakes, against a CPU busy running openpilot, before anything was listed. The
// confirmed connection is now kept and handed to the next dial of that same address —
// once — so the second login only happens when it is genuinely needed.
var (
	verifiedMu     sync.Mutex
	verifiedClient *ssh.Client
	verifiedAddr   string
)

func keepVerified(host string, port int, c *ssh.Client) {
	verifiedMu.Lock()
	defer verifiedMu.Unlock()
	if verifiedClient != nil && verifiedClient != c {
		verifiedClient.Close()
	}
	verifiedClient, verifiedAddr = c, hostAddr(host, port)
}

// takeVerified hands over the kept connection if it is for this address. Ownership moves
// to the caller, which closes it as it would any connection it dialled itself.
func takeVerified(host string, port int) *ssh.Client {
	verifiedMu.Lock()
	defer verifiedMu.Unlock()
	if verifiedClient == nil || verifiedAddr != hostAddr(host, port) {
		return nil
	}
	c := verifiedClient
	verifiedClient, verifiedAddr = nil, ""
	return c
}

// runCmd runs a command over an existing SSH client and returns combined output.
func runCmd(c *ssh.Client, cmd string) (string, error) {
	sess, err := c.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	out, err := sess.CombinedOutput(cmd)
	return string(out), err
}
