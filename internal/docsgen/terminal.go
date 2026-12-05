// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package docsgen

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"html/template"
	"regexp"
	"strings"
)

const TerminalPrompt = "jon@thewall:~$"

type TerminalRecording struct {
	Schema         int             `json:"schema"`
	Name           string          `json:"name"`
	Description    string          `json:"description"`
	Normalizations []string        `json:"normalizations"`
	Events         []TerminalEvent `json:"events"`
}

type TerminalEvent struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Directory      string   `json:"directory"`
	Argv           []string `json:"argv"`
	ExitStatus     int      `json:"exit_status"`
	ExpectedStatus int      `json:"expected_status"`
	Stdout         string   `json:"stdout"`
	Stderr         string   `json:"stderr"`
	Output         string   `json:"output"`
	Fingerprint    string   `json:"fingerprint"`
}

func (r TerminalRecording) Event(id string) (TerminalEvent, bool) {
	for _, event := range r.Events {
		if event.ID == id {
			return event, true
		}
	}
	return TerminalEvent{}, false
}

func validateTerminalRecording(recording TerminalRecording) error {
	if recording.Schema != 1 || recording.Name == "" || len(recording.Events) == 0 {
		return fmt.Errorf("terminal recording must use schema 1, have a name, and contain events")
	}
	seen := make(map[string]bool)
	for _, event := range recording.Events {
		if event.ID == "" || seen[event.ID] || event.Directory == "" || len(event.Argv) == 0 {
			return fmt.Errorf("terminal event %q has a duplicate ID or missing directory/argv", event.ID)
		}
		seen[event.ID] = true
		if event.ExitStatus != event.ExpectedStatus {
			return fmt.Errorf("terminal event %s exited %d, expected %d", event.ID, event.ExitStatus, event.ExpectedStatus)
		}
		if event.Fingerprint != terminalFingerprint(event) {
			return fmt.Errorf("terminal event %s output does not match its recorded command", event.ID)
		}
	}
	return nil
}

func terminalFingerprint(event TerminalEvent) string {
	event.Fingerprint = ""
	data, _ := json.Marshal(event)
	normalized := normalizeTerminalComparison(string(data))
	return fmt.Sprintf("%x", sha256.Sum256([]byte(normalized)))
}

var terminalComparisonPatterns = []struct {
	pattern     *regexp.Regexp
	replacement string
}{
	{regexp.MustCompile(`gotp1:[A-Za-z0-9_-]+`), "<packed>"},
	{regexp.MustCompile(`got1[a-z0-9]+`), "<repository>"},
	{regexp.MustCompile(`magnet:\S+`), "<magnet>"},
	{regexp.MustCompile(`127\.0\.0\.1:[0-9]+`), "127.0.0.1:<port>"},
	{regexp.MustCompile(`got (v[^\\"\n]+|[0-9a-f]{7,64})`), "got <version>"},
	{regexp.MustCompile(`\b[0-9a-f]{7,64}\b`), "<hash>"},
	{regexp.MustCompile(`pid [0-9]+`), "pid <pid>"},
	{regexp.MustCompile(`version [^,\n]+`), "version <version>"},
	{regexp.MustCompile(`uptime [^,\n]+`), "uptime <uptime>"},
	{regexp.MustCompile(`packs [0-9]+ bytes`), "packs <cache-bytes>"},
	{regexp.MustCompile(`total [0-9]+ bytes`), "total <cache-bytes>"},
	{regexp.MustCompile(` {2}bytes [0-9]+`), "  bytes <cache-bytes>"},
	{regexp.MustCompile(`verified downloaded [^;]+; repositories [0-9]+, torrents [0-9]+, peers [0-9]+, announces [0-9]+, tracker_announcing [0-9]+`), "verified <transfer-totals>"},
}

func normalizeTerminalComparison(text string) string {
	for _, normalization := range terminalComparisonPatterns {
		text = normalization.pattern.ReplaceAllString(text, normalization.replacement)
	}
	return text
}

func RenderTerminalEvent(event TerminalEvent) string {
	class := "terminal"
	if event.ExpectedStatus != 0 {
		class += " expected-failure"
	}
	var out strings.Builder
	out.WriteString(`<div class="` + class + `" data-terminal-id="` + template.HTMLEscapeString(event.ID) + `" data-expected-status="` + fmt.Sprint(event.ExpectedStatus) + `">`)
	out.WriteString(`<div class="terminal-meta"><span><strong>` + template.HTMLEscapeString(event.Title) + `</strong> · <code>` + template.HTMLEscapeString(event.ID) + `</code> · ` + template.HTMLEscapeString(event.Directory) + `</span>`)
	out.WriteString(`<button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for ` + template.HTMLEscapeString(event.ID) + `">Copy command</button></div>`)
	out.WriteString(`<pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal ` + template.HTMLEscapeString(event.ID) + `"><code>`)
	renderTerminalCommand(&out, shellCommand(event.Argv))
	renderTerminalOutput(&out, event.Output)
	out.WriteString(`</code></pre>`)
	status := "Expected and actual exit status: " + fmt.Sprint(event.ExitStatus)
	if event.ExpectedStatus != 0 {
		status = "Expected failure; actual exit status: " + fmt.Sprint(event.ExitStatus)
	}
	out.WriteString(`<p class="terminal-status">` + status + `; <span class="terminal-copy-status" aria-live="polite"></span></p>`)
	out.WriteString(`</div>` + "\n")
	return out.String()
}

func renderTerminalCommand(out *strings.Builder, command string) {
	out.WriteString(`<span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">` + TerminalPrompt + `</span> <span class="terminal-command-text">` + template.HTMLEscapeString(command) + `</span></span>` + "\n")
}

func renderTerminalOutput(out *strings.Builder, output string) {
	if output == "" {
		return
	}
	lines := strings.Split(strings.TrimSuffix(output, "\n"), "\n")
	for _, line := range lines {
		out.WriteString(`<span class="terminal-line terminal-output">` + template.HTMLEscapeString(line) + `</span>` + "\n")
	}
}

func shellCommand(argv []string) string {
	quoted := make([]string, len(argv))
	for i, argument := range argv {
		quoted[i] = shellQuote(argument)
	}
	return strings.Join(quoted, " ")
}

func shellQuote(argument string) string {
	if argument != "" {
		safe := true
		for _, r := range argument {
			if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./:=,@%+-", r) {
				safe = false
				break
			}
		}
		if safe {
			return argument
		}
	}
	return "'" + strings.ReplaceAll(argument, "'", `'"'"'`) + "'"
}

func renderLegacyConsole(console string) string {
	var out strings.Builder
	out.WriteString(`<div class="terminal historical"><div class="terminal-meta"><span>Historical captured console excerpt</span></div>`)
	out.WriteString(`<pre class="terminal-screen" tabindex="0" aria-label="Historical terminal excerpt"><code>`)
	continuation := false
	for _, line := range strings.Split(strings.TrimSuffix(console, "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "$ "):
			renderTerminalCommand(&out, strings.TrimPrefix(line, "$ "))
			continuation = strings.HasSuffix(line, `\`)
		case continuation:
			out.WriteString(`<span class="terminal-line terminal-command terminal-continuation"><span class="terminal-command-text">` + template.HTMLEscapeString(line) + `</span></span>` + "\n")
			continuation = strings.HasSuffix(line, `\`)
		default:
			out.WriteString(`<span class="terminal-line terminal-output">` + template.HTMLEscapeString(line) + `</span>` + "\n")
		}
	}
	out.WriteString(`</code></pre></div>` + "\n")
	return out.String()
}
