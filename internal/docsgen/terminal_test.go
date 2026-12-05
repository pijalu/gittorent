// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package docsgen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTerminalRendererSeparatesCommandsAndOutput(t *testing.T) {
	event := TerminalEvent{
		ID: "consumer-clone", Title: "Clone the shared publication", Directory: "consumer root",
		Argv:       []string{"got", "clone", "gotp1:token&<value>"},
		ExitStatus: 1, ExpectedStatus: 1, Stdout: "repository <got1>\n", Stderr: "got: read-only\n",
		Output: "repository <got1>\ngot: read-only\n",
	}
	html := string(RenderTerminalEvent(event))
	for _, want := range []string{
		`data-terminal-id="consumer-clone"`, `class="terminal-screen" tabindex="0"`,
		`class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span>`,
		`class="terminal-command-text">got clone &#39;gotp1:token&amp;&lt;value&gt;&#39;</span>`,
		`class="terminal-line terminal-output">repository &lt;got1&gt;</span>`,
		`class="terminal-line terminal-output">got: read-only</span>`,
		`aria-label="Copy command for consumer-clone"`, `Expected failure; actual exit status: 1`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("terminal HTML lacks %q:\n%s", want, html)
		}
	}
	if strings.Contains(html, `terminal-prompt" aria-hidden="true">$`) {
		t.Fatal("renderer used a generic prompt instead of the messenger-raven Easter egg")
	}
	commandStart := strings.Index(html, "terminal-command-text")
	outputStart := strings.Index(html, "terminal-output")
	if commandStart < 0 || outputStart < commandStart || strings.Contains(html[commandStart:outputStart], "repository") {
		t.Fatal("captured output was attached to the command rather than its own span")
	}
}

func TestLegacyConsoleBlocksUseTheSameTerminalComponent(t *testing.T) {
	html, err := markdownHTML("```console\n$ got status\\\n  --short\n clean\n$ got version\ngot v1\n```\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"jon@thewall:~$", "terminal-command-text", "terminal-output", `tabindex="0"`,
		"got status\\", "--short", "got v1",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("legacy terminal rendering lacks %q:\n%s", want, html)
		}
	}
	if strings.Contains(html, "language-console") {
		t.Fatalf("console fence was not transformed:\n%s", html)
	}
}

func TestTerminalRegenerationDetectsStaleAndMisattachedOutput(t *testing.T) {
	recording := TerminalRecording{
		Schema: 1, Name: "test",
		Events: []TerminalEvent{{
			ID: "publisher-init", Title: "Initialise", Directory: "publisher",
			Argv: []string{"got", "init"}, Output: "repository got1abc\n", Stdout: "repository got1abc\n",
		}},
	}
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "docs", "terminal-recording.json"), "")
	if err := WriteTerminalRecording(filepath.Join(root, "docs", "terminal-recording.json"), recording); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "docs", "quickstart-transcript.md")
	writeTestFile(t, path, "# Recording\n\n<!-- GOT_TERMINAL_TRANSCRIPT -->\n<!-- /GOT_TERMINAL_TRANSCRIPT -->\n")
	writeTestFile(t, filepath.Join(root, "README.md"), "# Test\n\n<!-- GOT_TERMINAL:publisher-init -->\n<!-- /GOT_TERMINAL -->\n")
	if err := RegenerateTerminalDocuments(root, false); err != nil {
		t.Fatalf("regenerate: %v", err)
	}
	if err := RegenerateTerminalDocuments(root, true); err != nil {
		t.Fatalf("fresh recording rejected: %v", err)
	}
	// Git for Windows may check text sources out with CRLF. Freshness compares
	// the same text without misclassifying those checkout line endings as drift.
	writeCRLFCheckout(t, root, "README.md", "docs/quickstart-transcript.md")
	if err := RegenerateTerminalDocuments(root, true); err != nil {
		t.Fatalf("CRLF checkout rejected: %v", err)
	}
	readme, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	stale := strings.Replace(string(readme), "repository got1abc", "invented output", 1)
	writeTestFile(t, filepath.Join(root, "README.md"), stale)
	if err := RegenerateTerminalDocuments(root, true); err == nil || !strings.Contains(err.Error(), "README.md") {
		t.Fatalf("stale output check = %v, want README.md failure", err)
	}
	if err := RegenerateTerminalDocuments(root, false); err != nil {
		t.Fatal(err)
	}
	recording.Events[0].Argv = []string{"got", "status"}
	if err := WriteTerminalRecording(filepath.Join(root, "docs", "terminal-recording.json"), recording); err != nil {
		t.Fatal(err)
	}
	if err := RegenerateTerminalDocuments(root, true); err == nil {
		t.Fatal("command change with stale excerpts was accepted")
	}
}

func writeCRLFCheckout(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, name := range names {
		path := filepath.Join(root, filepath.FromSlash(name))
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, path, strings.ReplaceAll(string(data), "\n", "\r\n"))
	}
}

func TestProjectTerminalExamplesAreCurrentAndSemantic(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	if err := RegenerateTerminalDocuments(root, true); err != nil {
		t.Fatalf("terminal documents are stale: %v", err)
	}
	out := filepath.Join(t.TempDir(), "site")
	if _, err := Generate(root, out); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	for _, name := range []string{"index.html", "README.html", "docs/quickstart/new-repository.html", "docs/quickstart-transcript.html"} {
		page := readGeneratedPage(t, out, name)
		if !strings.Contains(page, "jon@thewall:~$") || !strings.Contains(page, "terminal-output") {
			t.Errorf("%s lacks semantic recorded terminal examples", name)
		}
		if strings.Contains(page, "language-console") {
			t.Errorf("%s contains an unrendered console block", name)
		}
	}
}
