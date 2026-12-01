// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// remoteFlagFixture provisions the operator artifacts for one remote CLI
// test: TLS pair, Basic credential file, and one source root.
type remoteFlagFixture struct {
	dir       string
	certPath  string
	keyPath   string
	basicPath string
	rootsDir  string
}

func newRemoteFlagFixture(t *testing.T) *remoteFlagFixture {
	t.Helper()
	dir := t.TempDir()
	cert, key := generateTestCertificate(t, filepath.Join(dir, "tls"), "127.0.0.1")
	basic := filepath.Join(dir, "basic.json")
	if err := WriteCredentialFile(basic, []CredentialRecord{
		NewCredentialRecord("admin", "admin-pw", true),
	}); err != nil {
		t.Fatal(err)
	}
	roots := filepath.Join(dir, "roots")
	if err := os.MkdirAll(roots, 0o700); err != nil {
		t.Fatal(err)
	}
	return &remoteFlagFixture{dir: dir, certPath: cert, keyPath: key, basicPath: basic, rootsDir: roots}
}

func (f *remoteFlagFixture) daemonArgs(listen string, foreground bool) []string {
	args := []string{"daemon", "start"}
	if foreground {
		args = append(args, "--foreground")
	}
	return append(args,
		"--remote-listen", listen,
		"--remote-tls-cert", f.certPath,
		"--remote-tls-key", f.keyPath,
		"--remote-basic-file", f.basicPath,
		"--remote-source-roots", f.rootsDir)
}

// startForegroundRemote runs `got daemon start --foreground --remote-...` as
// a live process and waits for the remote listener to be reported.
func startForegroundRemote(t *testing.T, bin, stateDir string, args []string, extraEnv map[string]string) {
	t.Helper()
	cmd := execCommandEnv(t, bin, args, map[string]string{
		"GOT_DAEMON_STATE_DIR": stateDir,
		"GOT_DHT":              "off",
	}, extraEnv)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start foreground daemon: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		// The killed foreground serve leaves its diagnostic PID file behind;
		// remove it so no other test's drain wait lingers on a dead PID.
		_ = os.Remove(filepath.Join(stateDir, "daemon.pid"))
	})
}

func execCommandEnv(t *testing.T, bin string, args []string, baseEnv, extraEnv map[string]string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(bin, args...)
	env := append([]string{}, os.Environ()...)
	for k, v := range baseEnv {
		env = append(env, k+"="+v)
	}
	for k, v := range extraEnv {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	return cmd
}

// waitForRemoteListen polls the state root until the daemon reports a
// non-local listen endpoint.
func waitForRemoteListen(t *testing.T, stateDir string) string {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		st, err := tryStatus(stateDir)
		if err == nil && st.Listen != "" && st.Listen != "local" {
			return st.Listen
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("remote listener never reported")
	return ""
}

func TestCLIRemoteStartFlagsServe(t *testing.T) {
	bin := buildGot(t)
	f := newRemoteFlagFixture(t)
	stateDir := filepath.Join(f.dir, "state")
	// No stop cleanup here: the daemon in this test is a foreground child that
	// startForegroundRemote kills synchronously (and de-stale's its PID file)
	// — there is nothing detached to drain.

	startForegroundRemote(t, bin, stateDir, f.daemonArgs("127.0.0.1:0", true), nil)
	listen := waitForRemoteListen(t, stateDir)
	if listen == "" || listen == "local" {
		t.Fatalf("status does not name the remote listener: %q", listen)
	}

	// The served endpoint answers Basic-authenticated TLS health checks.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := DialRemote(ctx, RemoteTarget{Addr: listen, CACert: f.certPath, User: "admin", Password: "admin-pw"})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = c.Close() }()
	h, err := c.Health(ctx)
	if err != nil || !h.GetReady() {
		t.Fatalf("health over remote: %v", err)
	}

	// The operator sees the listener in status output.
	out, err := runGot(t, bin, stateDir, "daemon", "status")
	if err != nil {
		t.Fatalf("status: %v\n%s", err, out)
	}
	if !strings.Contains(out, listen) {
		t.Fatalf("status output does not name the remote listener %s:\n%s", listen, out)
	}
}

func TestCLIRemoteStartDetachedForwardsFlags(t *testing.T) {
	bin := buildGot(t)
	f := newRemoteFlagFixture(t)
	stateDir := filepath.Join(f.dir, "state")
	stopDaemon(t, bin, stateDir)

	out, err := runGot(t, bin, stateDir, f.daemonArgs("127.0.0.1:0", false)...)
	if err != nil {
		t.Fatalf("detached remote start: %v\n%s", err, out)
	}
	listen := waitForRemoteListen(t, stateDir)
	if listen == "" || listen == "local" {
		t.Fatalf("detached start did not open the remote listener: %q", listen)
	}

	// A second start must not silently change the remote configuration.
	out, err = runGot(t, bin, stateDir, "daemon", "start")
	if err == nil {
		t.Fatalf("plain re-start accepted a remote-configured daemon:\n%s", out)
	}
}

func TestCLIRemoteStartWildcardNeedsConfirmation(t *testing.T) {
	bin := buildGot(t)
	f := newRemoteFlagFixture(t)
	stateDir := filepath.Join(f.dir, "state")

	args := f.daemonArgs("0.0.0.0:0", false)
	out, err := runGot(t, bin, stateDir, args...)
	if err == nil {
		t.Fatalf("wildcard bind accepted without confirmation:\n%s", out)
	}
	if !strings.Contains(out, "--remote-public") {
		t.Fatalf("refusal does not name the confirmation flag:\n%s", out)
	}

	// Confirmed, the wildcard bind starts.
	confirmed := append(append([]string{}, args[:2]...), "--foreground")
	confirmed = append(confirmed, args[2:]...)
	confirmed = append(confirmed, "--remote-public")
	startForegroundRemote(t, bin, stateDir, confirmed, nil)
	listen := waitForRemoteListen(t, stateDir)
	if !strings.Contains(listen, ":") {
		t.Fatalf("wildcard listener malformed: %q", listen)
	}
}

func TestCLIRemoteStartIncompleteFlagsFail(t *testing.T) {
	bin := buildGot(t)
	f := newRemoteFlagFixture(t)
	stateDir := filepath.Join(f.dir, "state")

	for _, tc := range []struct {
		name string
		args []string
	}{
		{"listen only", []string{"daemon", "start", "--foreground", "--remote-listen", "127.0.0.1:0"}},
		{"cert without key", []string{"daemon", "start", "--foreground",
			"--remote-listen", "127.0.0.1:0", "--remote-tls-cert", f.certPath}},
		{"missing basic file", []string{"daemon", "start", "--foreground",
			"--remote-listen", "127.0.0.1:0", "--remote-tls-cert", f.certPath, "--remote-tls-key", f.keyPath}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runGot(t, bin, stateDir, tc.args...)
			if err == nil {
				t.Fatalf("incomplete remote configuration accepted:\n%s", out)
			}
		})
	}
}

// TestCLIRemoteStatusViaEndpoint proves client commands follow the endpoint:
// `got daemon status` against a remote endpoint reports the remote daemon,
// with the CA pin and Basic credentials from the documented inputs.
func TestCLIRemoteStatusViaEndpoint(t *testing.T) {
	bin := buildGot(t)
	harnessDir := t.TempDir()
	stateDir := filepath.Join(harnessDir, "state")
	cert, key := generateTestCertificate(t, filepath.Join(harnessDir, "tls"), "127.0.0.1")
	basic := filepath.Join(harnessDir, "basic.json")
	if err := WriteCredentialFile(basic, []CredentialRecord{
		NewCredentialRecord("client", "client-pw", false),
	}); err != nil {
		t.Fatal(err)
	}

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- Serve(context.Background(), stateDir, WithRemote(RemoteAccess{
			ListenAddr: "127.0.0.1:0", TLSCert: cert, TLSKey: key, BasicFile: basic,
		}))
	}()
	// In-process serve: stop over IPC, then wait for the drain so TempDir
	// removal cannot race the final writes. One grouped cleanup.
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if c, err := DialLocal(ctx, stateDir); err == nil {
			_, _ = c.Stop(ctx, 2)
			_ = c.Close()
		}
		waitDaemonExitAt(t, stateDir)
	})
	addr := waitForRemoteListen(t, stateDir)

	// The client's own state root is empty and stays empty: the command must
	// talk to the endpoint, never fall back to local IPC.
	clientState := filepath.Join(harnessDir, "client-state")
	out, err := runGotEnv(t, bin, clientState, map[string]string{
		"GOT_DAEMON_ENDPOINT": addr,
		"GOT_REMOTE_CA":       cert,
		"GOT_REMOTE_USER":     "client",
		"GOT_DAEMON_PASSWORD": "client-pw",
	}, "daemon", "status")
	if err != nil {
		t.Fatalf("remote status: %v\n%s", err, out)
	}
	if !strings.Contains(out, addr) {
		t.Fatalf("remote status does not name the endpoint %s:\n%s", addr, out)
	}
	if strings.Contains(out, "daemon not running") {
		t.Fatalf("remote status fell back to the empty local state:\n%s", out)
	}

	// Wrong password: the refusal names the endpoint, not the credential.
	out, err = runGotEnv(t, bin, clientState, map[string]string{
		"GOT_DAEMON_ENDPOINT": addr,
		"GOT_REMOTE_CA":       cert,
		"GOT_REMOTE_USER":     "client",
		"GOT_DAEMON_PASSWORD": "hunter2",
	}, "daemon", "status")
	if err == nil {
		t.Fatalf("wrong password accepted:\n%s", out)
	}

	select {
	case err := <-serveErr:
		if err != nil {
			t.Fatalf("remote serve exited: %v", err)
		}
	default:
	}
}
