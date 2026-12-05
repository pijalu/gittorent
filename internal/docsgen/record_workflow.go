// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package docsgen

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// RecordTerminals executes the public workflows with real got and Git binaries.
// Every displayed command and its output come from the same recorded process.
func RecordTerminals(workDir, binDir string) (TerminalRecording, error) {
	r, err := newTerminalRecorder(workDir, binDir)
	if err != nil {
		return TerminalRecording{}, err
	}
	defer r.cleanup()
	if err := r.recordInitialWorkflow(); err != nil {
		return TerminalRecording{}, err
	}
	if err := r.recordPushAndDivergence(); err != nil {
		return TerminalRecording{}, err
	}
	if err := r.recordExistingGitWorkflow(); err != nil {
		return TerminalRecording{}, err
	}
	recording := TerminalRecording{
		Schema: 1, Name: "current-directory-loopback-v1",
		Description: "Real executions with isolated global identity, caches, and daemon state. Loopback listener and discovery flags are test-only; the temporary root is normalized to /work.",
		Normalizations: []string{
			"The recorder replaces only the temporary filesystem root with /work in displayed commands and output.",
			"Comparison fingerprints normalize repository IDs, packed links, magnets, object hashes, ports, PIDs, versions, uptime, and transfer counters; rendered excerpts retain the captured values.",
			"The consumer clone consumes the exact share token captured from publisher-publish; no locator is handwritten.",
		},
		Events: r.events,
	}
	for i := range recording.Events {
		recording.Events[i].Fingerprint = terminalFingerprint(recording.Events[i])
	}
	if err := validateTerminalRecording(recording); err != nil {
		return TerminalRecording{}, err
	}
	return recording, nil
}

func (r *terminalRecorder) recordInitialWorkflow() error {
	if err := runTerminalSteps(
		func() error {
			return r.run(r.pubEnv, "publisher-version", "Print the got version", "publisher", r.publisher, 0, r.got(), "version")
		},
		func() error {
			return r.run(r.pubEnv, "publisher-init", "Initialise a new repository", "publisher", r.publisher, 0, r.got(), "init")
		},
		func() error {
			return os.WriteFile(filepath.Join(r.publisher, "README.md"), []byte("# published with got\n"), 0o644)
		},
		func() error {
			return r.run(r.pubEnv, "publisher-add", "Stage the first file", "publisher", r.publisher, 0, r.got(), "add", "README.md")
		},
		func() error {
			return r.run(r.pubEnv, "publisher-commit", "Commit with global Git identity", "publisher", r.publisher, 0, r.got(), "commit", "-m", "first commit")
		},
	); err != nil {
		return err
	}
	nested := filepath.Join(r.publisher, "docs", "guide")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		return err
	}
	if err := r.run(r.pubEnv, "publisher-status-nested", "Discover the repository from a nested directory", "publisher/docs/guide", nested, 0, r.got(), "status"); err != nil {
		return err
	}
	publish, err := r.start(r.pubEnv, "publisher-publish", "Publish and share sequence 1 (loopback recording)", "publisher", r.publisher, r.got(),
		"publish", "--listen", "127.0.0.1:0", "--offline", "--no-tracker")
	if err != nil {
		return err
	}
	if err := publish.waitFor("serving; press ctrl-c to stop"); err != nil {
		return err
	}
	r.share = capturedLine(publish.output.String(), "share ")
	r.repository = capturedLine(publish.output.String(), "repository ")
	if !strings.HasPrefix(r.share, "gotp1:") || !strings.HasPrefix(r.repository, "got1") {
		return fmt.Errorf("publication did not produce a repository and packed share token:\n%s", publish.output.String())
	}
	r.checkout = filepath.Join(r.consumer, r.repository)
	if err := runTerminalSteps(
		func() error {
			return r.run(r.conEnv, "consumer-clone", "Clone the exact shared token with an inferred destination", "consumer root", r.consumer, 0, r.got(), "clone", "--offline", "--no-tracker", r.share)
		},
		func() error {
			return r.run(r.conEnv, "consumer-remote", "Inspect the follow origin", "consumer", r.checkout, 0, r.got(), "remote")
		},
		func() error {
			return r.run(r.conEnv, "consumer-pull", "Pull in the inferred current checkout", "consumer", r.checkout, 0, r.got(), "pull")
		},
	); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(r.checkout, "README.md")); err != nil {
		return fmt.Errorf("inferred consumer checkout: %w", err)
	}
	if err := publish.stop(backgroundExitStatus()); err != nil {
		return err
	}
	return runTerminalSteps(
		func() error {
			return r.run(r.pubEnv, "publisher-daemon-status", "Inspect daemon seeding after foreground handoff", "publisher", r.publisher, 0, r.got(), "daemon", "status")
		},
		func() error { r.peer = capturedLoopbackPeer(r.lastEvent().Stdout); return nil },
		func() error {
			return r.run(r.conEnv, "consumer-daemon-statistics", "Inspect verified consumer transfer totals", "consumer", r.checkout, 0, r.got(), "daemon", "statistics")
		},
		func() error {
			return r.run(r.conEnv, "consumer-cache-info", "Inspect the verified cache", "consumer", r.checkout, 0, r.got(), "cache", "info")
		},
	)
}

func (r *terminalRecorder) recordPushAndDivergence() error {
	if r.peer == "" {
		return fmt.Errorf("publisher daemon has no loopback peer")
	}
	pointer := filepath.Join(r.publisher, ".git", "got", "pointer.json")
	if err := runTerminalSteps(
		func() error {
			return r.run(r.pubEnv, "publisher-second-clone", "Create an authorized second publisher checkout", "work root", r.root, 0, r.got(), "clone", "--pointer", pointer, "--peer", r.peer, "--offline", "--no-tracker", r.author)
		},
		func() error {
			return r.run(r.pubEnv, "publisher-configure-push", "Configure the publisher push remote", "second publisher", r.author, 0, "git", "remote", "set-url", "origin", "got::"+pointer)
		},
		func() error {
			return os.WriteFile(filepath.Join(r.author, "pushed.txt"), []byte("published through got push\n"), 0o644)
		},
		func() error {
			return r.run(r.pubEnv, "publisher-add-push", "Stage a publisher update", "second publisher", r.author, 0, r.got(), "add", "pushed.txt")
		},
		func() error {
			return r.run(r.pubEnv, "publisher-commit-push", "Commit the publisher update", "second publisher", r.author, 0, r.got(), "commit", "-m", "pushed commit")
		},
		func() error {
			return r.run(r.pubEnv, "publisher-push", "Push through the authenticated publisher daemon", "second publisher", r.author, 0, r.got(), "push", "origin", "main")
		},
		func() error {
			return r.run(r.conEnv, "consumer-pull-update", "Pull sequence 2 with explicit loopback locators", "consumer", r.checkout, 0, r.got(), "pull", "--pointer", pointer, "--peer", r.peer, "--offline", "--no-tracker")
		},
		func() error {
			return r.run(r.conEnv, "consumer-config-name", "Set a consumer-local commit name", "consumer", r.checkout, 0, "git", "config", "user.name", "Documentation Consumer")
		},
		func() error {
			return r.run(r.conEnv, "consumer-config-email", "Set a consumer-local commit email", "consumer", r.checkout, 0, "git", "config", "user.email", "consumer@example.com")
		},
	); err != nil {
		return err
	}
	return r.recordDivergenceAndRecovery(pointer)
}

func (r *terminalRecorder) recordDivergenceAndRecovery(pointer string) error {
	if err := runTerminalSteps(
		func() error {
			return os.WriteFile(filepath.Join(r.checkout, "local-note.txt"), []byte("consumer local change\n"), 0o644)
		},
		func() error {
			return r.run(r.conEnv, "consumer-add-local", "Stage a consumer-local commit", "consumer", r.checkout, 0, r.got(), "add", "local-note.txt")
		},
		func() error {
			return r.run(r.conEnv, "consumer-commit-local", "Commit consumer-local work", "consumer", r.checkout, 0, r.got(), "commit", "-m", "consumer note")
		},
		func() error {
			return os.WriteFile(filepath.Join(r.author, "pushed-again.txt"), []byte("a second publisher update\n"), 0o644)
		},
		func() error {
			return r.run(r.pubEnv, "publisher-add-second", "Stage another publisher update", "second publisher", r.author, 0, r.got(), "add", "pushed-again.txt")
		},
		func() error {
			return r.run(r.pubEnv, "publisher-commit-second", "Commit another publisher update", "second publisher", r.author, 0, r.got(), "commit", "-m", "second pushed commit")
		},
		func() error {
			return r.run(r.pubEnv, "publisher-push-second", "Publish sequence 3 by authenticated push", "second publisher", r.author, 0, r.got(), "push", "origin", "main")
		},
		func() error {
			return r.run(r.conEnv, "consumer-diverged", "Expect a diverged pull to preserve local work", "consumer", r.checkout, 1, r.got(), "pull", "--pointer", pointer, "--peer", r.peer, "--offline", "--no-tracker")
		},
		func() error {
			return r.run(r.conEnv, "consumer-rebase", "Replay the local commit onto the publisher tip", "consumer", r.checkout, 0, r.got(), "rebase")
		},
		func() error {
			return r.run(r.conEnv, "consumer-read-only", "Expect an anonymous publisher write to fail", "consumer", r.checkout, 128, "git", "push", "got::"+pointer, "main")
		},
		func() error {
			return r.run(r.conEnv, "consumer-fsck", "Verify the rebased Git repository", "consumer", r.checkout, 0, "git", "fsck", "--strict", "--no-dangling", "--no-progress")
		},
	); err != nil {
		return err
	}
	if output := r.eventOutput("consumer-read-only"); !strings.Contains(output, "read-only") && !strings.Contains(output, "needs a running daemon") {
		return fmt.Errorf("anonymous push did not explain the keyed-write boundary:\n%s", output)
	}
	seed, err := r.start(r.conEnv, "consumer-seed", "Seed the verified cache explicitly (loopback recording)", "consumer", r.checkout, r.got(),
		"seed", "--listen", "127.0.0.1:0", "--offline", "--no-tracker")
	if err != nil {
		return err
	}
	if err := seed.waitFor("serving; press ctrl-c to stop"); err != nil {
		return err
	}
	if err := seed.stop(backgroundExitStatus()); err != nil {
		return err
	}
	if err := r.run(r.pubEnv, "publisher-daemon-stop", "Stop publisher daemon seeding deliberately", "publisher", r.publisher, 0, r.got(), "daemon", "stop"); err != nil {
		return err
	}
	serve, err := r.start(r.pubEnv, "publisher-serve", "Recover recorded publications with got serve", "publisher", r.publisher, r.got(),
		"serve", "--listen", "127.0.0.1:0", "--offline", "--no-tracker")
	if err != nil {
		return err
	}
	if err := serve.waitFor("serving; press ctrl-c to stop"); err != nil {
		return err
	}
	return serve.stop(backgroundExitStatus())
}

func (r *terminalRecorder) recordExistingGitWorkflow() error {
	pointer := filepath.Join(r.existing, ".git", "got", "pointer.json")
	if err := runTerminalSteps(
		func() error {
			return r.run(r.pubEnv, "existing-git-create", "Create a practice checkout with canonical Git", "work root", r.root, 0, "git", "init", "-b", "trunk", "existing")
		},
		func() error {
			return os.WriteFile(filepath.Join(r.existing, "README.md"), []byte("# existing Git repository\n"), 0o644)
		},
		func() error {
			return r.run(r.pubEnv, "existing-git-add", "Stage with canonical Git", "existing Git publisher", r.existing, 0, "git", "add", "README.md")
		},
		func() error {
			return r.run(r.pubEnv, "existing-git-commit", "Commit with canonical Git", "existing Git publisher", r.existing, 0, "git", "commit", "-m", "initial Git commit")
		},
		func() error {
			return r.run(r.pubEnv, "existing-git-init", "Add got to the existing Git checkout", "existing Git publisher", r.existing, 0, r.got(), "init")
		},
		func() error {
			return r.run(r.pubEnv, "existing-git-init-again", "Repeat additive got initialisation", "existing Git publisher", r.existing, 0, r.got(), "init")
		},
	); err != nil {
		return err
	}
	publish, err := r.start(r.pubEnv, "existing-git-publish", "Publish the existing Git repository", "existing Git publisher", r.existing, r.got(),
		"publish", "--listen", "127.0.0.1:0", "--offline", "--no-tracker")
	if err != nil {
		return err
	}
	if err := publish.waitFor("serving; press ctrl-c to stop"); err != nil {
		return err
	}
	consumer := filepath.Join(r.root, "existing-consumer")
	if err := r.run(r.conEnv, "existing-git-clone", "Clone the publication with canonical Git", "work root", r.root, 0, "git", "clone", "got::"+pointer, consumer); err != nil {
		return err
	}
	if err := publish.stop(backgroundExitStatus()); err != nil {
		return err
	}
	return r.run(r.conEnv, "existing-git-fsck", "Verify the canonical Git clone", "existing Git consumer", consumer, 0, "git", "fsck", "--strict", "--no-dangling", "--no-progress")
}

func runTerminalSteps(steps ...func() error) error {
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

func capturedLine(output, prefix string) string {
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(line, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(line, prefix))
		}
	}
	return ""
}

func capturedLoopbackPeer(status string) string {
	for _, line := range strings.Split(status, "\n") {
		if !strings.HasPrefix(line, "swarm: listening on ") {
			continue
		}
		for _, address := range strings.Split(strings.TrimPrefix(line, "swarm: listening on "), ",") {
			if address = strings.TrimSpace(address); strings.HasPrefix(address, "127.0.0.1:") {
				return address
			}
		}
	}
	return ""
}

func (r *terminalRecorder) lastEvent() TerminalEvent { return r.events[len(r.events)-1] }
func (r *terminalRecorder) eventOutput(id string) string {
	for _, event := range r.events {
		if event.ID == id {
			return event.Output
		}
	}
	return ""
}

func backgroundExitStatus() int {
	if runtime.GOOS == "windows" {
		return -1
	}
	return 0
}
