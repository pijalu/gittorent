// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package docsgen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var terminalSourceDocuments = []string{
	"README.md", "docs/index.html", "docs/quickstart/new-repository.md",
	"docs/quickstart/existing-git.md", "docs/quickstart/consumer.md",
	"docs/quickstart/push.md", "docs/quickstart-transcript.md",
}

var requiredTerminalExamples = map[string][]string{
	"README.md":                         {"publisher-publish", "consumer-clone"},
	"docs/index.html":                   {"publisher-publish"},
	"docs/quickstart/new-repository.md": {"publisher-init", "publisher-commit", "publisher-publish"},
	"docs/quickstart/existing-git.md":   {"existing-git-init", "existing-git-publish"},
	"docs/quickstart/consumer.md":       {"consumer-clone", "consumer-pull", "consumer-diverged"},
	"docs/quickstart/push.md":           {"publisher-push"},
}

func ReadTerminalRecording(path string) (TerminalRecording, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return TerminalRecording{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var recording TerminalRecording
	if err := decoder.Decode(&recording); err != nil {
		return TerminalRecording{}, fmt.Errorf("parse terminal recording: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return TerminalRecording{}, fmt.Errorf("parse terminal recording: multiple JSON values")
	}
	if err := validateTerminalRecording(recording); err != nil {
		return TerminalRecording{}, err
	}
	return recording, nil
}

func CompareTerminalRecordings(recorded, replayed TerminalRecording) error {
	if err := validateTerminalRecording(recorded); err != nil {
		return fmt.Errorf("recorded terminals: %w", err)
	}
	if err := validateTerminalRecording(replayed); err != nil {
		return fmt.Errorf("replayed terminals: %w", err)
	}
	if recorded.Schema != replayed.Schema || recorded.Name != replayed.Name || len(recorded.Events) != len(replayed.Events) {
		return fmt.Errorf("terminal replay schema/name/event count differs")
	}
	for i, want := range recorded.Events {
		got := replayed.Events[i]
		if want.ID != got.ID || want.Title != got.Title || want.Directory != got.Directory {
			return fmt.Errorf("terminal replay event %d is %s, expected %s with the same title and directory", i, got.ID, want.ID)
		}
		if want.Fingerprint != got.Fingerprint {
			return fmt.Errorf("terminal replay %s differs after documented dynamic-value normalization", want.ID)
		}
	}
	return nil
}

func WriteTerminalRecording(path string, recording TerminalRecording) error {
	for i := range recording.Events {
		recording.Events[i].Fingerprint = terminalFingerprint(recording.Events[i])
	}
	if err := validateTerminalRecording(recording); err != nil {
		return err
	}
	data, err := json.MarshalIndent(recording, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func RegenerateTerminalDocuments(root string, check bool) error {
	path := filepath.Join(root, "docs", "terminal-recording.json")
	recording, err := ReadTerminalRecording(path)
	if err != nil {
		return fmt.Errorf("read terminal recording: %w", err)
	}
	var stale []string
	for _, name := range terminalSourceDocuments {
		isStale, err := regenerateTerminalSource(root, name, recording, check)
		if err != nil {
			return err
		}
		if isStale {
			stale = append(stale, name)
		}
	}
	if len(stale) > 0 {
		sort.Strings(stale)
		return fmt.Errorf("stale terminal documentation %v; run 'make terminals'", stale)
	}
	return checkTerminalCoverageManifest(root)
}

func regenerateTerminalSource(root, name string, recording TerminalRecording, check bool) (bool, error) {
	path := filepath.Join(root, filepath.FromSlash(name))
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Text checkouts may use CRLF on Windows. Compare the same document text
	// without treating checkout line endings as generated terminal drift.
	source := strings.ReplaceAll(string(data), "\r\n", "\n")
	rendered, err := regenerateTerminalDocument(name, source, recording)
	if err != nil || rendered == source {
		return false, err
	}
	if check {
		return true, nil
	}
	return false, os.WriteFile(path, []byte(rendered), 0o644)
}

func checkTerminalCoverageManifest(root string) error {
	_, err := os.Stat(filepath.Join(root, "docs", "navigation.json"))
	if err == nil {
		return requireTerminalExampleCoverage(root)
	}
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func regenerateTerminalDocument(name, source string, recording TerminalRecording) (string, error) {
	if name == "docs/quickstart-transcript.md" {
		return regenerateTranscript(source, recording)
	}
	return regenerateTerminalMarkers(source, recording)
}

var terminalMarker = regexp.MustCompile(`(?s)<!-- GOT_TERMINAL:([a-z0-9,-]+) -->.*?<!-- /GOT_TERMINAL -->`)

func regenerateTerminalMarkers(source string, recording TerminalRecording) (string, error) {
	matches := terminalMarker.FindAllStringSubmatchIndex(source, -1)
	if strings.Count(source, "<!-- /GOT_TERMINAL -->") != len(matches) {
		return "", fmt.Errorf("unpaired GOT_TERMINAL marker")
	}
	var out strings.Builder
	last := 0
	for _, match := range matches {
		out.WriteString(source[last:match[0]])
		ids := source[match[2]:match[3]]
		out.WriteString("<!-- GOT_TERMINAL:" + ids + " -->\n")
		for _, id := range strings.Split(ids, ",") {
			event, ok := recording.Event(id)
			if !ok {
				return "", fmt.Errorf("terminal marker names unknown event %q", id)
			}
			out.WriteString(RenderTerminalEvent(event))
		}
		out.WriteString("<!-- /GOT_TERMINAL -->")
		last = match[1]
	}
	out.WriteString(source[last:])
	return out.String(), nil
}

func regenerateTranscript(source string, recording TerminalRecording) (string, error) {
	const begin = "<!-- GOT_TERMINAL_TRANSCRIPT -->"
	const end = "<!-- /GOT_TERMINAL_TRANSCRIPT -->"
	start := strings.Index(source, begin)
	finish := strings.Index(source, end)
	if start < 0 || finish < start {
		return "", fmt.Errorf("quickstart transcript needs paired GOT_TERMINAL_TRANSCRIPT markers")
	}
	var out strings.Builder
	out.WriteString(source[:start+len(begin)])
	out.WriteString("\n")
	for _, event := range recording.Events {
		out.WriteString("\n## " + event.Title + "\n\n")
		out.WriteString("Working-directory role: `" + event.Directory + "`.\n\n")
		out.WriteString(RenderTerminalEvent(event))
	}
	out.WriteString("\n" + end)
	out.WriteString(source[finish+len(end):])
	return out.String(), nil
}

func requireTerminalExampleCoverage(root string) error {
	for name, ids := range requiredTerminalExamples {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			return err
		}
		for _, id := range ids {
			if !strings.Contains(string(data), "<!-- GOT_TERMINAL:"+id+" -->") {
				return fmt.Errorf("%s lacks named terminal example %s", name, id)
			}
		}
	}
	return nil
}
