// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package docsgen

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

func TestSourcesIncludesEveryProjectOwnedMarkdownFile(t *testing.T) {
	root := t.TempDir()
	included := []string{
		"README.md", "AGENTS.md", "bugs.md", "docs/guide.md",
		"docs/plan/documentation.md", "internal/example/README.md", "skills/got/SKILL.md",
	}
	for _, name := range append(included, "LICENSE") {
		writeTestFile(t, filepath.Join(root, filepath.FromSlash(name)), "# "+name+"\n")
	}
	for _, name := range []string{
		".git/README.md", ".goa/session.md", "research/vendor/README.md",
		"bin/generated.md", "dist/site/generated.md", "third_party/vendor/README.md",
	} {
		writeTestFile(t, filepath.Join(root, filepath.FromSlash(name)), "not project documentation\n")
	}

	got, err := Sources(root)
	if err != nil {
		t.Fatalf("Sources: %v", err)
	}
	want := append(included, "LICENSE")
	sort.Strings(want)
	if !slices.Equal(got, want) {
		t.Fatalf("Sources = %q, want complete project-owned inventory %q", got, want)
	}
}

func TestGeneratedProjectSiteIncludesEveryDocument(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "site")
	report, err := Generate(root, out)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	documents := projectDocuments(t, root)
	if report.Documents != len(documents) {
		t.Fatalf("rendered %d documents, inventory has %d", report.Documents, len(documents))
	}
	if report.Pages < len(documents)+2 { // landing page plus catalogue
		t.Fatalf("rendered %d HTML pages for %d documents", report.Pages, len(documents))
	}
	if report.Links == 0 {
		t.Fatal("link crawler checked no links")
	}
	assertGeneratedDocuments(t, out, documents)
	assertDocumentCatalogue(t, out, documents)
}

func assertGeneratedDocuments(t *testing.T, out string, documents []string) {
	t.Helper()
	for _, source := range documents {
		target := strings.TrimSuffix(source, filepath.Ext(source)) + ".html"
		data, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(target)))
		if err != nil {
			t.Errorf("read rendered %s: %v", source, err)
			continue
		}
		text := string(data)
		if !strings.Contains(text, `class="document-index"`) || !strings.Contains(text, "Source: <code>"+source+"</code>") {
			t.Errorf("%s lacks local navigation or its source label", target)
		}
	}
}

func assertDocumentCatalogue(t *testing.T, out string, documents []string) {
	t.Helper()
	catalogue, err := os.ReadFile(filepath.Join(out, "documents.html"))
	if err != nil {
		t.Fatalf("read document catalogue: %v", err)
	}
	for _, source := range documents {
		if !strings.Contains(string(catalogue), ">"+source+"<") {
			t.Errorf("document catalogue omits %s", source)
		}
	}
}

func TestGeneratedSiteUsesTopicLedNavigation(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "site")
	if _, err := Generate(root, out); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	page, err := os.ReadFile(filepath.Join(out, "README.html"))
	if err != nil {
		t.Fatal(err)
	}
	assertTopicNavigation(t, string(page))
	landing, err := os.ReadFile(filepath.Join(out, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	assertLandingTasks(t, string(landing))
}

func assertTopicNavigation(t *testing.T, text string) {
	t.Helper()
	for _, want := range []string{
		"Get started", "Publish &amp; seed", "Consume", "Use with Git", "Operate",
		"Concepts &amp; security", "Reference",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("topic navigation lacks %q", want)
		}
	}
	navigation := generatedNavigationRoute("README.html", text)
	if strings.Contains(navigation, ">AGENTS.md<") || strings.Contains(navigation, ">docs/plan.md<") {
		t.Fatalf("primary topic navigation still exposes filenames as its structure:\n%s", navigation)
	}
}

func assertLandingTasks(t *testing.T, landing string) {
	t.Helper()
	for _, want := range []string{
		`data-topic="getting-started"`, `data-topic="publishing"`, `data-topic="using-git"`,
		"docs/quickstart/new-repository.html", "docs/quickstart/existing-git.html",
		"docs/quickstart/consumer.html", "docs/reference.html", "topics/agents.html",
	} {
		if !strings.Contains(landing, want) {
			t.Errorf("landing page lacks %q", want)
		}
	}
}

func TestProjectQuickstartsUseCurrentDirectoryDefaults(t *testing.T) {
	root := filepath.Clean("../..")
	for _, name := range []string{"README.md", "skills/got/SKILL.md"} {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		for _, want := range []string{
			"Publisher quickstart", "Consumer quickstart", "got init", "got commit",
			"got push", "share gotp1:", "got daemon statistics", "got clone",
			"got pull", "got rebase", "got daemon jobs list", "got cache info", "got seed",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not contain %q", name, want)
			}
		}
		assertCurrentDirectoryQuickstart(t, name, text)
	}

	for _, name := range []string{
		"docs/quickstart/new-repository.md", "docs/quickstart/existing-git.md",
		"docs/quickstart/consumer.md", "docs/quickstart/push.md",
	} {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		assertCurrentDirectoryQuickstart(t, name, string(data))
	}
}

func assertCurrentDirectoryQuickstart(t *testing.T, name, text string) {
	t.Helper()
	// Git for Windows commonly checks Markdown out with CRLF line endings.
	text = strings.ReplaceAll(text, "\r\n", "\n")
	blocks := regexp.MustCompile("(?ms)^```sh\\n(.*?)^```").FindAllStringSubmatch(text, -1)
	if len(blocks) == 0 {
		t.Errorf("%s has no executable shell procedures", name)
	}
	for _, block := range blocks {
		for _, flag := range []string{"--repo", "--user"} {
			if strings.Contains(block[1], flag) {
				t.Errorf("%s ordinary shell procedure contains advanced %s override:\n%s", name, flag, block[1])
			}
		}
	}
}

func TestCurrentDirectoryQuickstartAcceptsCRLF(t *testing.T) {
	assertCurrentDirectoryQuickstart(t, "CRLF checkout", "```sh\r\ngot init\r\ngot add .\r\n```\r\n")
}

func TestQuickstartIsAConciseTaskIndex(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "quickstart.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if lines := strings.Count(text, "\n"); lines > 70 {
		t.Errorf("quickstart index has %d lines; focused procedures leaked back into the index", lines)
	}
	for _, destination := range []string{
		"quickstart/new-repository.md", "quickstart/existing-git.md",
		"quickstart/consumer.md", "quickstart/push.md", "troubleshooting.md",
	} {
		if !strings.Contains(text, destination) {
			t.Errorf("quickstart index omits %s", destination)
		}
	}
	for _, formerProcedure := range []string{"## 1. Initialise", "## Publisher quickstart", "## Consumer quickstart"} {
		if strings.Contains(text, formerProcedure) {
			t.Errorf("quickstart index still contains long procedure heading %q", formerProcedure)
		}
	}
}

func TestValidateRejectsBrokenLinksAndGitHubDocumentContent(t *testing.T) {
	out := t.TempDir()
	writeTestFile(t, filepath.Join(out, "index.html"), `<!doctype html><html><body>
<a href="missing.html">missing</a>
<a href="https://github.com/pijalu/got/blob/main/docs/concepts.md">external document</a>
</body></html>`)
	_, err := Validate(out)
	if err == nil {
		t.Fatal("Validate accepted a missing local target and a GitHub document-content link")
	}
	for _, want := range []string{"missing.html", "GitHub document-content"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Validate error %q does not contain %q", err, want)
		}
	}
}

func TestGenerateRewritesRelativeLinksAndChecksFragments(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"AGENTS.md", "LICENSE", "skills/got/SKILL.md", "docs/quickstart.md", "docs/reference.md"} {
		writeTestFile(t, filepath.Join(root, filepath.FromSlash(name)), "# Placeholder\n")
	}
	writeTestFile(t, filepath.Join(root, "README.md"), "# Project title\n\n[Guide](docs/guide.md#second-heading)\n")
	writeTestFile(t, filepath.Join(root, "docs/guide.md"), "# Guide\n\n[Home](../README.md#project-title)\n\n## Second heading\n")
	writeTestFile(t, filepath.Join(root, "docs/index.html"), `<!doctype html><html><body><a href="https://github.com/pijalu/got/blob/main/docs/guide.md#second-heading">Guide</a><!-- GOT_TOPIC_NAVIGATION --></body></html>`)
	writeTestFile(t, filepath.Join(root, "docs/navigation.json"), `{"topics":[{"id":"getting-started","title":"Getting started","items":[{"label":"Guide","source":"docs/guide.md"},{"label":"Quick start","source":"docs/quickstart.md"},{"label":"Readme","source":"README.md"}]},{"id":"reference","title":"Reference","items":[{"label":"Reference","source":"docs/reference.md"},{"label":"Agent","source":"AGENTS.md"},{"label":"Skill","source":"skills/got/SKILL.md"},{"label":"License","source":"LICENSE"}]}]}`)
	writeTestFile(t, filepath.Join(root, "docs/assets/site.css"), "body{}\n")
	writeTestFile(t, filepath.Join(root, "docs/assets/terminal.js"), "// terminal controls\n")
	writeTestFile(t, filepath.Join(root, "assets/raven.svg"), "<svg xmlns=\"http://www.w3.org/2000/svg\"></svg>\n")
	out := filepath.Join(t.TempDir(), "site")
	if _, err := Generate(root, out); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	readme, err := os.ReadFile(filepath.Join(out, "README.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), `href="docs/guide.html#second-heading"`) {
		t.Fatalf("relative Markdown link was not rewritten:\n%s", readme)
	}
	landing, err := os.ReadFile(filepath.Join(out, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(landing), `href="docs/guide.html#second-heading"`) {
		t.Fatalf("landing-page document redirect was not rewritten:\n%s", landing)
	}
}

func projectDocuments(t *testing.T, root string) []string {
	t.Helper()
	set := map[string]bool{"LICENSE": true}
	excluded := map[string]bool{
		".git": true, ".goa": true, "research": true,
		"bin": true, "dist": true, "third_party": true,
	}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			if !strings.Contains(rel, "/") && excluded[rel] {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(entry.Name(), ".md") {
			set[rel] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	documents := make([]string, 0, len(set))
	for source := range set {
		documents = append(documents, source)
	}
	sort.Strings(documents)
	return documents
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(fmt.Errorf("write %s: %w", path, err))
	}
}
