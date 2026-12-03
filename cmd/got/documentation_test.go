// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestAgentSkillCoversDispatchedCommands prevents the operating manual from
// drifting behind the binary's actual command surface.
func TestAgentSkillCoversDispatchedCommands(t *testing.T) {
	skill := readAgentSkill(t)
	commands := make(map[string]bool)
	for name := range dispatchTable() {
		commands[name] = true
	}
	for name := range localCommands {
		commands[name] = true
	}
	commands["version"] = true
	commands["help"] = true
	for name := range commands {
		pattern := regexp.MustCompile(`\bgot ` + regexp.QuoteMeta(name) + `\b`)
		if !pattern.MatchString(skill) {
			t.Errorf("agent skill has no invocation of got %s", name)
		}
	}
}

func TestAgentSkillCoversOperationalFeatureSurface(t *testing.T) {
	skill := readAgentSkill(t)
	for _, want := range []string{
		"got daemon start", "got daemon stop", "got daemon status", "got daemon statistics",
		"got daemon repo add", "got daemon repo list", "got daemon repo show",
		"got daemon repo remove", "got daemon repo rescan",
		"got daemon jobs list", "got daemon jobs show", "got daemon jobs cancel", "got daemon jobs watch",
		"got cache info", "got cache prune", "got resolve", "got serve", "got seed", "got push",
		"--remote-listen", "--remote-tls-cert", "--remote-tls-key", "--remote-basic-file",
		"--remote-source-roots", "--remote-public", "--remote-ca-file", "--remote-basic-user",
		"--max-upload", "--max-download", "--max-peers", "--chunk-bytes",
		"--tracker", "--tracker-list", "--no-tracker", "--bootstrap", "--no-announce", "--offline",
		"gotp1:", "magnet:", "follow:", "--pointer", "--torrent", "--id",
		"ML-DSA-87", "Ed25519", "BEP-44",
	} {
		if !strings.Contains(skill, want) {
			t.Errorf("agent skill omits operational feature %q", want)
		}
	}
	for _, env := range []string{
		"GOT_CACHE", "GOT_CHUNK_BYTES", "GOT_DAEMON", "GOT_DAEMON_ENDPOINT",
		"GOT_DAEMON_PASSWORD", "GOT_DAEMON_STATE_DIR", "GOT_DEBUG", "GOT_DHT",
		"GOT_DHT_BOOTSTRAP", "GOT_DHT_LISTEN", "GOT_FETCH_TIMEOUT", "GOT_MAX_DOWNLOAD",
		"GOT_MAX_PEERS", "GOT_MAX_UPLOAD", "GOT_NO_DAEMON", "GOT_NO_TRACKER", "GOT_PEERS",
		"GOT_REMOTE_CA", "GOT_REMOTE_LISTEN", "GOT_REMOTE_USER", "GOT_TRACKERS", "GOT_TRACKER_LIST",
	} {
		if !strings.Contains(skill, env) {
			t.Errorf("agent skill omits environment variable %s", env)
		}
	}
}

func readAgentSkill(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "skills", "got", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
