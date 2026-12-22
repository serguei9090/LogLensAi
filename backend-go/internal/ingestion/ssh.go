package ingestion

import (
	"bufio"
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// sshConnectTimeout bounds the initial TCP+handshake dial, since this loop
// otherwise has no equivalent to paramiko's implicit socket timeout.
const sshConnectTimeout = 10 * time.Second

// SSHLoader tails a remote file over SSH (`tail -n 0 -f <path>`) and pushes
// observed lines into a SharedSource, so they fan out through the same
// subscriber/broadcast path as a local FileTailer. Ports ssh_loader.py's
// SSHLoader.
type SSHLoader struct {
	Host            string
	Port            int
	Username        string
	Password        string
	Filepath        string
	SourceID        string
	KnownHostsPath  string
	HostKey         string
	HostKeyCallback ssh.HostKeyCallback

	manager *SharedSourceManager

	mu      sync.Mutex
	running bool
	stopCh  chan struct{}
	doneCh  chan struct{}
	client  *ssh.Client
}

// NewSSHLoader builds a loader for host:port/filepath, publishing observed
// lines under sourceID via manager.
func NewSSHLoader(host string, port int, username, password, filepath, sourceID string, manager *SharedSourceManager) *SSHLoader {
	return &SSHLoader{
		Host:     host,
		Port:     port,
		Username: username,
		Password: password,
		Filepath: filepath,
		SourceID: sourceID,
		manager:  manager,
	}
}

// Running reports whether the tail loop is currently active.
func (l *SSHLoader) Running() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.running
}

// resolveHostKeyCallback builds a fail-closed SSH host key verifier.
// Precedence: explicit HostKeyCallback > pinned HostKey (SHA256 fingerprint or
// OpenSSH public key) > KnownHostsPath (defaulting to ~/.ssh/known_hosts).
func (l *SSHLoader) resolveHostKeyCallback() (ssh.HostKeyCallback, error) {
	if l.HostKeyCallback != nil {
		return l.HostKeyCallback, nil
	}

	if pinned := strings.TrimSpace(l.HostKey); pinned != "" {
		if strings.HasPrefix(pinned, "SHA256:") {
			return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
				got := ssh.FingerprintSHA256(key)
				if subtle.ConstantTimeCompare([]byte(got), []byte(pinned)) != 1 {
					return fmt.Errorf(
						"SSH host key verification failed for %s: pinned fingerprint %q did not match server key %q",
						hostname, pinned, got,
					)
				}
				return nil
			}, nil
		}

		pubKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(pinned))
		if err != nil {
			return nil, fmt.Errorf(
				"invalid pinned host_key: expected a SHA256:... fingerprint or OpenSSH public key: %w",
				err,
			)
		}
		fixed := ssh.FixedHostKey(pubKey)
		return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			if err := fixed(hostname, remote, key); err != nil {
				return fmt.Errorf(
					"SSH host key verification failed for %s: server key %q did not match pinned host_key: %w",
					hostname, ssh.FingerprintSHA256(key), err,
				)
			}
			return nil
		}, nil
	}

	knownHostsPath, err := l.resolveKnownHostsPath()
	if err != nil {
		return nil, err
	}

	cb, err := knownhosts.New(knownHostsPath)
	if err != nil {
		port := l.Port
		if port == 0 {
			port = 22
		}
		if os.IsNotExist(err) {
			return nil, fmt.Errorf(
				"SSH host key verification failed: known_hosts file %q not found; add the host key (e.g. via ssh-keyscan -p %d %s >> %s) or supply a pinned host_key",
				knownHostsPath, port, l.Host, knownHostsPath,
			)
		}
		return nil, fmt.Errorf("SSH host key verification failed: unable to load known_hosts file %q: %w", knownHostsPath, err)
	}

	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		err := cb(hostname, remote, key)
		if err == nil {
			return nil
		}
		var keyErr *knownhosts.KeyError
		if errors.As(err, &keyErr) {
			fp := ssh.FingerprintSHA256(key)
			if len(keyErr.Want) > 0 {
				return fmt.Errorf(
					"SSH host key verification failed: host key mismatch for %s (got %s); remote host identification has changed (possible MITM attack): %w",
					hostname, fp, err,
				)
			}
			port := l.Port
			if port == 0 {
				port = 22
			}
			return fmt.Errorf(
				"SSH host key verification failed: unknown host key for %s (fingerprint %s); add the host key to %s (e.g. via ssh-keyscan -p %d %s >> %s) or supply a pinned host_key: %w",
				hostname, fp, knownHostsPath, port, l.Host, knownHostsPath, err,
			)
		}
		return fmt.Errorf("SSH host key verification failed for %s: %w", hostname, err)
	}, nil
}

func (l *SSHLoader) resolveKnownHostsPath() (string, error) {
	p := strings.TrimSpace(l.KnownHostsPath)
	if p == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("SSH host key verification failed: unable to determine home directory for ~/.ssh/known_hosts: %w", err)
		}
		return filepath.Join(home, ".ssh", "known_hosts"), nil
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("SSH host key verification failed: unable to expand home directory in %q: %w", p, err)
		}
		if p == "~" {
			return home, nil
		}
		return filepath.Join(home, p[2:]), nil
	}
	return p, nil
}

// Connect establishes and authenticates the SSH connection, enforcing host key
// verification before credentials are sent. Calling Start() will reuse an
// already-established connection if Connect() was called first.
func (l *SSHLoader) Connect() error {
	l.mu.Lock()
	if l.client != nil {
		l.mu.Unlock()
		return nil
	}
	l.mu.Unlock()

	hostKeyCallback, err := l.resolveHostKeyCallback()
	if err != nil {
		log.Printf("[SSH] Host key verification setup failed for %s: %v", l.Host, err)
		return err
	}

	port := l.Port
	if port == 0 {
		port = 22
	}

	config := &ssh.ClientConfig{
		User:            l.Username,
		Auth:            []ssh.AuthMethod{ssh.Password(l.Password)},
		HostKeyCallback: hostKeyCallback,
		Timeout:         sshConnectTimeout,
	}

	addr := net.JoinHostPort(l.Host, strconv.Itoa(port))
	client, err := ssh.Dial("tcp", addr, config)
	if err != nil {
		log.Printf("[SSH] Failed to connect to %s: %v", l.Host, err)
		return err
	}

	l.mu.Lock()
	if l.client != nil {
		l.mu.Unlock()
		_ = client.Close()
		return nil
	}
	l.client = client
	l.mu.Unlock()
	return nil
}

// Start connects (if not already connected via Connect) and begins tailing in
// the background. Ports SSHLoader.start.
func (l *SSHLoader) Start() error {
	l.mu.Lock()
	if l.running {
		l.mu.Unlock()
		return nil
	}
	l.mu.Unlock()

	if err := l.Connect(); err != nil {
		return err
	}

	l.mu.Lock()
	if l.running {
		l.mu.Unlock()
		return nil
	}
	client := l.client
	if client == nil {
		l.mu.Unlock()
		return fmt.Errorf("SSH connection closed before tail loop started")
	}
	l.running = true
	l.stopCh = make(chan struct{})
	l.doneCh = make(chan struct{})
	l.mu.Unlock()

	go l.tailLoop(client)
	return nil
}

// Stop signals the tail loop to end, force-closes the SSH connection to
// unblock any in-flight read, and waits (bounded) for the loop to exit.
// Ports SSHLoader.stop.
func (l *SSHLoader) Stop() {
	l.mu.Lock()
	if !l.running {
		client := l.client
		l.client = nil
		l.mu.Unlock()
		if client != nil {
			_ = client.Close()
		}
		return
	}
	l.running = false
	close(l.stopCh)
	client := l.client
	doneCh := l.doneCh
	l.mu.Unlock()

	if client != nil {
		_ = client.Close()
	}

	if doneCh != nil {
		select {
		case <-doneCh:
		case <-time.After(2 * time.Second):
		}
	}
}

// tailLoop runs `tail -n 0 -f <quoted path>` on an established SSH client and
// pushes every line of stdout into this source's SharedSource until Stop() is
// called or the connection/command ends. Ports SSHLoader._tail_loop.
func (l *SSHLoader) tailLoop(client *ssh.Client) {
	defer func() {
		_ = client.Close()
		l.mu.Lock()
		if l.client == client {
			l.client = nil
		}
		l.running = false
		l.mu.Unlock()
		close(l.doneCh)
	}()

	session, err := client.NewSession()
	if err != nil {
		log.Printf("[SSH] Failed to open session for %s: %v", l.Host, err)
		return
	}
	defer session.Close()

	stdout, err := session.StdoutPipe()
	if err != nil {
		log.Printf("[SSH] Failed to get stdout pipe for %s: %v", l.Host, err)
		return
	}

	cmd := "tail -n 0 -f " + shellQuote(l.Filepath)
	if err := session.Start(cmd); err != nil {
		log.Printf("[SSH] Failed to start tail command on %s: %v", l.Host, err)
		return
	}

	// SSH loaders have no local file for SharedSource to fsnotify-watch —
	// lines arrive exclusively via PushLine below, matching
	// `self._manager.get_source(self.source_id)` (no filepath) in
	// ssh_loader.py.
	shared := l.manager.GetSource(l.SourceID, "")

	reader := bufio.NewReader(stdout)
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			shared.PushLine(strings.TrimSpace(line))
		}
		if err != nil {
			select {
			case <-l.stopCh:
			default:
				log.Printf("[SSH] Tail loop ended for %s: %v", l.Host, err)
			}
			return
		}

		select {
		case <-l.stopCh:
			return
		default:
		}
	}
}

// shellUnsafeChars mirrors Python shlex.quote's `_find_unsafe` pattern:
// anything outside this set forces quoting.
var shellUnsafeChars = regexp.MustCompile(`[^\w@%+=:,./-]`)

// shellQuote POSIX-shell-quotes s, porting Python's shlex.quote (used by
// ssh_loader.py to safely embed the remote path in `tail -n 0 -f <path>`).
func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	if !shellUnsafeChars.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}
