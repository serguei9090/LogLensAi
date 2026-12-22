package ingestion

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// testSSHServer is a minimal in-process SSH server (golang.org/x/crypto/ssh
// server mode) that accepts one fixed username/password and, for every
// "exec" request on a session channel, hands the requested command string
// to onExec along with the channel to write "remote command output" to —
// enough to exercise SSHLoader's real dial/auth/exec/read path without a
// real sshd.
type testSSHServer struct {
	addr         string
	username     string
	password     string
	hostPubKey   ssh.PublicKey
	passwordHits *atomic.Int32
}

func writeTestKnownHosts(t *testing.T, addr string, pubKey ssh.PublicKey) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "known_hosts")
	line := knownhosts.Line([]string{knownhosts.Normalize(addr)}, pubKey) + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatalf("writing known_hosts: %v", err)
	}
	return path
}

func startTestSSHServer(t *testing.T, onExec func(ch ssh.Channel, cmd string)) testSSHServer {
	t.Helper()

	const username = "testuser"
	const password = "testpass"

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generating host key: %v", err)
	}
	signer, err := ssh.NewSignerFromSigner(priv)
	if err != nil {
		t.Fatalf("building signer: %v", err)
	}

	var passwordHits atomic.Int32
	config := &ssh.ServerConfig{
		PasswordCallback: func(conn ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			passwordHits.Add(1)
			if conn.User() == username && string(pass) == password {
				return nil, nil
			}
			return nil, fmt.Errorf("denied")
		},
	}
	config.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handleTestSSHConn(t, conn, config, onExec)
		}
	}()

	return testSSHServer{
		addr:         ln.Addr().String(),
		username:     username,
		password:     password,
		hostPubKey:   signer.PublicKey(),
		passwordHits: &passwordHits,
	}
}

func handleTestSSHConn(t *testing.T, conn net.Conn, config *ssh.ServerConfig, onExec func(ssh.Channel, string)) {
	sshConn, chans, reqs, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	defer sshConn.Close()
	go ssh.DiscardRequests(reqs)

	for newCh := range chans {
		if newCh.ChannelType() != "session" {
			_ = newCh.Reject(ssh.UnknownChannelType, "unsupported channel type")
			continue
		}
		channel, requests, err := newCh.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer channel.Close()
			for req := range requests {
				switch req.Type {
				case "exec":
					var payload struct{ Command string }
					if err := ssh.Unmarshal(req.Payload, &payload); err != nil {
						_ = req.Reply(false, nil)
						continue
					}
					_ = req.Reply(true, nil)
					onExec(channel, payload.Command)
				default:
					if req.WantReply {
						_ = req.Reply(false, nil)
					}
				}
			}
		}()
	}
}

// TestSSHLoader_TailsRemoteCommandOutput verifies SSHLoader dials, runs
// `tail -n 0 -f <quoted path>`, and pushes every line of the (fake) remote
// command's stdout into its SharedSource, where subscribers receive it —
// the same fan-out path a local FileTailer uses.
func TestSSHLoader_TailsRemoteCommandOutput(t *testing.T) {
	var gotCmd string
	var cmdMu sync.Mutex

	srv := startTestSSHServer(t, func(ch ssh.Channel, cmd string) {
		cmdMu.Lock()
		gotCmd = cmd
		cmdMu.Unlock()

		fmt.Fprint(ch, "remote line one\n")
		fmt.Fprint(ch, "remote line two\n")
		// Deliberately leave the channel open — SSHLoader's tail loop keeps
		// reading until Stop() force-closes the connection, same as a real
		// `tail -f` that never exits on its own.
	})

	host, portStr, err := net.SplitHostPort(srv.addr)
	if err != nil {
		t.Fatalf("SplitHostPort: %v", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("Atoi(%q): %v", portStr, err)
	}

	store := newTestLogStore(t)
	mgr := NewSharedSourceManager(store)

	var mu sync.Mutex
	var received []string
	shared := mgr.GetSource("ssh-src-1", "") // pre-subscribe before Start so no lines are missed
	subID := shared.Subscribe(func(line string, lineID int64) {
		mu.Lock()
		received = append(received, line)
		mu.Unlock()
	})
	defer shared.Unsubscribe(subID)

	loader := NewSSHLoader(host, port, srv.username, srv.password, "/var/log/app.log", "ssh-src-1", mgr)
	loader.KnownHostsPath = writeTestKnownHosts(t, srv.addr, srv.hostPubKey)
	if err := loader.Start(); err != nil {
		t.Fatalf("loader.Start: %v", err)
	}
	defer loader.Stop()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := len(received) >= 2
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	mu.Lock()
	got := append([]string(nil), received...)
	mu.Unlock()

	if len(got) != 2 || got[0] != "remote line one" || got[1] != "remote line two" {
		t.Fatalf("received = %v, want [remote line one, remote line two]", got)
	}

	cmdMu.Lock()
	cmd := gotCmd
	cmdMu.Unlock()
	wantCmd := "tail -n 0 -f /var/log/app.log"
	if cmd != wantCmd {
		t.Errorf("remote command = %q, want %q", cmd, wantCmd)
	}
}

// TestSSHLoader_StopUnblocksReadAndJoins verifies Stop() force-closes the
// connection to unblock the tail loop's read and returns promptly rather
// than hanging, even though the fake `tail -f` never closes its own
// channel.
func TestSSHLoader_StopUnblocksReadAndJoins(t *testing.T) {
	srv := startTestSSHServer(t, func(ch ssh.Channel, cmd string) {
		fmt.Fprint(ch, "one line\n")
		// never close/exit — simulates tail -f running forever
	})

	host, portStr, _ := net.SplitHostPort(srv.addr)
	port, _ := strconv.Atoi(portStr)

	mgr := NewSharedSourceManager(newTestLogStore(t))
	loader := NewSSHLoader(host, port, srv.username, srv.password, "/var/log/app.log", "ssh-src-2", mgr)
	loader.KnownHostsPath = writeTestKnownHosts(t, srv.addr, srv.hostPubKey)
	if err := loader.Start(); err != nil {
		t.Fatalf("loader.Start: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !loader.Running() {
		time.Sleep(10 * time.Millisecond)
	}
	if !loader.Running() {
		t.Fatal("loader never reported Running() after Start")
	}

	stopped := make(chan struct{})
	go func() {
		loader.Stop()
		close(stopped)
	}()

	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("Stop() did not return within 3s")
	}

	if loader.Running() {
		t.Error("loader still reports Running() after Stop()")
	}
}

// TestSSHLoader_RejectsUnknownHostKeyBeforePassword verifies that connecting
// with an empty known_hosts file rejects the server during the SSH handshake
// before PasswordCallback is ever invoked.
func TestSSHLoader_RejectsUnknownHostKeyBeforePassword(t *testing.T) {
	srv := startTestSSHServer(t, func(ch ssh.Channel, cmd string) {
		t.Errorf("unexpected exec %q after host key rejection", cmd)
	})
	host, portStr, _ := net.SplitHostPort(srv.addr)
	port, _ := strconv.Atoi(portStr)

	emptyKnownHosts := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(emptyKnownHosts, nil, 0o600); err != nil {
		t.Fatalf("creating empty known_hosts: %v", err)
	}

	mgr := NewSharedSourceManager(newTestLogStore(t))
	loader := NewSSHLoader(host, port, srv.username, srv.password, "/var/log/app.log", "ssh-src-unknown", mgr)
	loader.KnownHostsPath = emptyKnownHosts

	err := loader.Start()
	if err == nil {
		loader.Stop()
		t.Fatal("expected Start() to fail for unknown host key, got nil")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "unknown host key") {
		t.Errorf("error = %q, want mention of unknown host key", err.Error())
	}
	if hits := srv.passwordHits.Load(); hits != 0 {
		t.Fatalf("PasswordCallback called %d times, want 0 (credentials must not be sent before host key verification)", hits)
	}
	if loader.Running() {
		t.Error("loader reported Running() after failed Start()")
	}
}

// TestSSHLoader_RejectsMismatchedHostKeyBeforePassword verifies that a host
// key mismatch in known_hosts fails closed before sending credentials.
func TestSSHLoader_RejectsMismatchedHostKeyBeforePassword(t *testing.T) {
	srv := startTestSSHServer(t, func(ch ssh.Channel, cmd string) {
		t.Errorf("unexpected exec %q after host key mismatch", cmd)
	})
	host, portStr, _ := net.SplitHostPort(srv.addr)
	port, _ := strconv.Atoi(portStr)

	// Generate a different host key to seed known_hosts.
	_, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generating other key: %v", err)
	}
	otherSigner, err := ssh.NewSignerFromSigner(otherPriv)
	if err != nil {
		t.Fatalf("building other signer: %v", err)
	}

	mgr := NewSharedSourceManager(newTestLogStore(t))
	loader := NewSSHLoader(host, port, srv.username, srv.password, "/var/log/app.log", "ssh-src-mismatch", mgr)
	loader.KnownHostsPath = writeTestKnownHosts(t, srv.addr, otherSigner.PublicKey())

	err = loader.Start()
	if err == nil {
		loader.Stop()
		t.Fatal("expected Start() to fail for mismatched host key, got nil")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "mismatch") {
		t.Errorf("error = %q, want mention of mismatch", err.Error())
	}
	if hits := srv.passwordHits.Load(); hits != 0 {
		t.Fatalf("PasswordCallback called %d times, want 0", hits)
	}
}

// TestSSHLoader_FailsClosedWhenKnownHostsMissing verifies that a missing
// known_hosts file fails closed before dialing or sending credentials.
func TestSSHLoader_FailsClosedWhenKnownHostsMissing(t *testing.T) {
	srv := startTestSSHServer(t, func(ch ssh.Channel, cmd string) {
		t.Errorf("unexpected exec %q when known_hosts is missing", cmd)
	})
	host, portStr, _ := net.SplitHostPort(srv.addr)
	port, _ := strconv.Atoi(portStr)

	mgr := NewSharedSourceManager(newTestLogStore(t))
	loader := NewSSHLoader(host, port, srv.username, srv.password, "/var/log/app.log", "ssh-src-missing", mgr)
	loader.KnownHostsPath = filepath.Join(t.TempDir(), "does_not_exist_known_hosts")

	err := loader.Start()
	if err == nil {
		loader.Stop()
		t.Fatal("expected Start() to fail when known_hosts is missing, got nil")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "not found") {
		t.Errorf("error = %q, want mention of not found", err.Error())
	}
	if hits := srv.passwordHits.Load(); hits != 0 {
		t.Fatalf("PasswordCallback called %d times, want 0", hits)
	}
}

// TestSSHLoader_PinnedHostKey verifies both SHA256 fingerprint pinning and
// OpenSSH public key pinning succeed on match and reject on mismatch before
// credentials are sent.
func TestSSHLoader_PinnedHostKey(t *testing.T) {
	srv := startTestSSHServer(t, func(ch ssh.Channel, cmd string) {
		fmt.Fprint(ch, "pinned ok\n")
	})
	host, portStr, _ := net.SplitHostPort(srv.addr)
	port, _ := strconv.Atoi(portStr)

	mgr := NewSharedSourceManager(newTestLogStore(t))

	// 1. Mismatched SHA256 fingerprint must be rejected before password auth.
	badLoader := NewSSHLoader(host, port, srv.username, srv.password, "/var/log/app.log", "ssh-src-pin-bad", mgr)
	badLoader.HostKey = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if err := badLoader.Start(); err == nil {
		badLoader.Stop()
		t.Fatal("expected Start() to fail for mismatched pinned fingerprint")
	}
	if hits := srv.passwordHits.Load(); hits != 0 {
		t.Fatalf("PasswordCallback called %d times on bad pin, want 0", hits)
	}

	// 2. Matching SHA256 fingerprint must succeed even without known_hosts.
	fpLoader := NewSSHLoader(host, port, srv.username, srv.password, "/var/log/app.log", "ssh-src-pin-fp", mgr)
	fpLoader.KnownHostsPath = filepath.Join(t.TempDir(), "nonexistent")
	fpLoader.HostKey = ssh.FingerprintSHA256(srv.hostPubKey)
	if err := fpLoader.Start(); err != nil {
		t.Fatalf("Start() with matching SHA256 fingerprint failed: %v", err)
	}
	fpLoader.Stop()

	// 3. Matching OpenSSH authorized_key line must succeed.
	pubLoader := NewSSHLoader(host, port, srv.username, srv.password, "/var/log/app.log", "ssh-src-pin-pub", mgr)
	pubLoader.KnownHostsPath = filepath.Join(t.TempDir(), "nonexistent")
	pubLoader.HostKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(srv.hostPubKey)))
	if err := pubLoader.Start(); err != nil {
		t.Fatalf("Start() with matching OpenSSH public key failed: %v", err)
	}
	pubLoader.Stop()
}

// TestShellQuote ports shlex.quote's contract for the paths this loader
// actually needs to embed in a shell command.
func TestShellQuote(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "''"},
		{"/var/log/app.log", "/var/log/app.log"},
		{"simple-name_1.log", "simple-name_1.log"},
		{"/var/log/my app.log", "'/var/log/my app.log'"},
		{"it's a path", `'it'"'"'s a path'`},
	}
	for _, tc := range cases {
		if got := shellQuote(tc.in); got != tc.want {
			t.Errorf("shellQuote(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
