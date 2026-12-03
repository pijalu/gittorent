// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	crand "crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/daemon"
)

// mustTestCertificate provisions a loopback TLS pair for flag tests.
func mustTestCertificate(t *testing.T) (certPath, keyPath string) {
	t.Helper()
	dir := t.TempDir()
	// generateTestCertificate lives in the daemon package; build an
	// equivalent self-signed pair here to keep the cmd tests self-contained.
	priv, err := ecdsa.GenerateKey(elliptic.P384(), crand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	serial, err := crand.Int(crand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		t.Fatalf("generate serial: %v", err)
	}
	tmpl := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{Organization: []string{"got test"}},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(crand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	certPath = filepath.Join(dir, "cert.pem")
	keyPath = filepath.Join(dir, "key.pem")
	certOut := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	keyOut := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(certPath, certOut, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, keyOut, 0o600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
}

// remoteFlagsForTest parses daemon-start style flags into remoteServeFlags.
func remoteFlagsForTest(t *testing.T, args ...string) remoteServeFlags {
	t.Helper()
	fs := newFlagSet("daemon start")
	f := registerRemoteServeFlags(fs)
	if err := fs.Parse(args); err != nil {
		t.Fatalf("parse remote flags: %v", err)
	}
	return f
}

func TestRemoteServeConfigRequiresEverything(t *testing.T) {
	cert, key := mustTestCertificate(t)
	basic := filepath.Join(t.TempDir(), "basic.json")
	if err := daemon.WriteCredentialFile(basic, []daemon.CredentialRecord{
		daemon.NewCredentialRecord("admin", "pw", true),
	}); err != nil {
		t.Fatal(err)
	}

	// Nothing requested: remote stays off, the default posture (§6).
	if _, wants, err := remoteFlagsForTest(t).serveConfig(); err != nil || wants {
		t.Fatalf("no flags: wants=%v err=%v", wants, err)
	}
	// Partial configuration is an operator error naming the missing piece.
	if _, _, err := remoteFlagsForTest(t, "--remote-listen", "127.0.0.1:0").serveConfig(); err == nil {
		t.Fatal("listen alone accepted")
	}
	// The complete loopback configuration validates.
	f := remoteFlagsForTest(t,
		"--remote-listen", "127.0.0.1:0",
		"--remote-tls-cert", cert,
		"--remote-tls-key", key,
		"--remote-basic-file", basic,
	)
	cfg, wants, err := f.serveConfig()
	if err != nil || !wants {
		t.Fatalf("complete loopback config: wants=%v err=%v", wants, err)
	}
	if cfg.IsWildcardBind() {
		t.Fatal("loopback misdetected as wildcard")
	}
}

func TestRemoteServeConfigWildcardRefusedWithoutConfirmation(t *testing.T) {
	cert, key := mustTestCertificate(t)
	basic := filepath.Join(t.TempDir(), "basic.json")
	f := remoteFlagsForTest(t,
		"--remote-listen", "0.0.0.0:4430",
		"--remote-tls-cert", cert,
		"--remote-tls-key", key,
		"--remote-basic-file", basic,
	)
	_, _, err := f.serveConfig()
	if err == nil || !strings.Contains(err.Error(), "--remote-public") {
		t.Fatalf("wildcard refusal must name --remote-public, got: %v", err)
	}
	// Confirmed, it validates and forwards the confirmation to the child.
	confirmed := remoteFlagsForTest(t,
		"--remote-listen", "0.0.0.0:4430",
		"--remote-tls-cert", cert,
		"--remote-tls-key", key,
		"--remote-basic-file", basic,
		"--remote-public",
	)
	_, wants, err := confirmed.serveConfig()
	if err != nil || !wants {
		t.Fatalf("confirmed wildcard: wants=%v err=%v", wants, err)
	}
	child := confirmed.childArgs()
	if !hasArg(child, "--remote-public") {
		t.Fatalf("child args lose the confirmation: %v", child)
	}
	if !hasArg(child, "--remote-listen") {
		t.Fatalf("child args lose the listener: %v", child)
	}
}

func TestRemoteServeConfigSourceRootsSplit(t *testing.T) {
	cert, key := mustTestCertificate(t)
	basic := filepath.Join(t.TempDir(), "basic.json")
	sep := string(filepath.ListSeparator)
	f := remoteFlagsForTest(t,
		"--remote-listen", "127.0.0.1:0",
		"--remote-tls-cert", cert,
		"--remote-tls-key", key,
		"--remote-basic-file", basic,
		"--remote-source-roots", "/srv/a"+sep+"/srv/b",
	)
	cfg, _, err := f.serveConfig()
	if err != nil {
		t.Fatalf("roots config: %v", err)
	}
	if len(cfg.SourceRoots) != 2 || cfg.SourceRoots[0] != "/srv/a" || cfg.SourceRoots[1] != "/srv/b" {
		t.Fatalf("source roots not split: %v", cfg.SourceRoots)
	}
}

// TestRemoteTargetPasswordResolution pins the credential input channels
// (§6/§8): flag/env for CA and user, environment or echo-free prompt for the
// password, and a clear error when neither is available.
func TestRemoteTargetPasswordResolution(t *testing.T) {
	clearRemoteClientEnv(t)

	settings := daemon.Settings{Endpoint: "daemond.example:4430", StateDir: "/tmp/unused"}
	fs := newFlagSet("daemon status")
	remote := registerRemoteClientFlags(fs)

	// No password channel: the error names GOT_DAEMON_PASSWORD and the prompt.
	if _, err := remote.remoteTarget(settings); err == nil || !strings.Contains(err.Error(), "GOT_DAEMON_PASSWORD") {
		t.Fatalf("missing password: %v", err)
	}

	// Environment carries the password for automation.
	t.Setenv(daemon.EnvPassword, "from-env")
	t.Setenv(daemon.EnvRemoteCA, "/ca/from/env.pem")
	t.Setenv(daemon.EnvRemoteUser, "env-user")
	target, err := remote.remoteTarget(settings)
	if err != nil {
		t.Fatalf("env credentials: %v", err)
	}
	if target.Password != "from-env" || target.User != "env-user" || target.CACert != "/ca/from/env.pem" {
		t.Fatalf("env resolution wrong: %+v", target)
	}

	// Explicit flags outrank the environment (§7 precedence).
	if err := fs.Parse([]string{"--remote-ca-file", "/flag/ca.pem", "--remote-basic-user", "flag-user"}); err != nil {
		t.Fatal(err)
	}
	target, err = remote.remoteTarget(settings)
	if err != nil {
		t.Fatalf("flag credentials: %v", err)
	}
	if target.User != "flag-user" || target.CACert != "/flag/ca.pem" {
		t.Fatalf("flags must outrank env: %+v", target)
	}
}

// TestRemoteTargetPromptsWithoutEcho exercises the terminal prompt seam.
func TestRemoteTargetPromptsWithoutEcho(t *testing.T) {
	clearRemoteClientEnv(t)
	original := readPasswordPrompt
	t.Cleanup(func() { readPasswordPrompt = original })
	prompted := ""
	readPasswordPrompt = func(prompt string) (string, error) {
		prompted = prompt
		return "typed-secret", nil
	}

	fs := newFlagSet("daemon status")
	remote := registerRemoteClientFlags(fs)
	if err := fs.Parse([]string{"--remote-basic-user", "admin"}); err != nil {
		t.Fatal(err)
	}
	// Pretend stdin is a terminal so the prompt path runs.
	origIsTerminal := isStdinTerminal
	t.Cleanup(func() { isStdinTerminal = origIsTerminal })
	isStdinTerminal = func() bool { return true }

	target, err := remote.remoteTarget(daemon.Settings{Endpoint: "d.example:1"})
	if err != nil {
		t.Fatalf("prompt path: %v", err)
	}
	if target.Password != "typed-secret" {
		t.Fatalf("prompted password lost: %q", target.Password)
	}
	if !strings.Contains(prompted, "admin") {
		t.Fatalf("prompt does not name the user: %q", prompted)
	}
}

func clearRemoteClientEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{daemon.EnvPassword, daemon.EnvRemoteCA, daemon.EnvRemoteUser} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}

func hasArg(args []string, name string) bool {
	for _, a := range args {
		if a == name {
			return true
		}
	}
	return false
}
