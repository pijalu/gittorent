// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package docsgen

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestNavigationManifestClassifiesEveryDocument(t *testing.T) {
	_, bySource, sections := loadProjectNavigation(t)
	classified := make(map[string]bool)
	var classify func([]navigationSection)
	classify = func(topics []navigationSection) {
		for _, topic := range topics {
			for _, item := range topic.Items {
				classified[item.Source] = true
			}
			classify(topic.Topics)
		}
	}
	classify(sections)
	for source := range bySource {
		if !classified[source] {
			t.Errorf("navigation manifest has no classified route for %s", source)
		}
	}
}

func TestGeneratedTopicPagesAndBreadcrumbs(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "site")
	if _, err := Generate(root, out); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	for _, id := range []string{
		"getting-started", "publishing", "consuming", "using-git",
		"operations", "concepts-security", "reference", "agents",
	} {
		page, err := os.ReadFile(filepath.Join(out, "topics", id+".html"))
		if err != nil {
			t.Errorf("read generated %s topic: %v", id, err)
			continue
		}
		if !strings.Contains(string(page), `class="breadcrumbs"`) {
			t.Errorf("topic %s has no breadcrumb navigation", id)
		}
	}
	agents := readGeneratedPage(t, out, "topics/agents.html")
	for _, want := range []string{"Reference", "Agents &amp; automation", "../AGENTS.html", "../skills/got/SKILL.html"} {
		if !strings.Contains(agents, want) {
			t.Errorf("agent topic lacks %q", want)
		}
	}
	readme := readGeneratedPage(t, out, "README.html")
	if !strings.Contains(readme, `href="topics/getting-started.html"`) || !strings.Contains(readme, `class="breadcrumbs"`) {
		t.Fatalf("ordinary document lacks common topic navigation and breadcrumbs:\n%s", readme)
	}
	css := readGeneratedPage(t, out, "assets/site.css")
	if !strings.Contains(css, "@media (max-width: 32rem)") || !strings.Contains(css, ".document-index") {
		t.Error("topic navigation has no narrow-screen layout")
	}
}

func TestAgentDocumentsAreConfinedToContributorRoutes(t *testing.T) {
	root, _, sections := loadProjectNavigation(t)
	agentTopic, ok := findTestTopic(sections, "agents")
	if !ok {
		t.Fatal("navigation has no contributor/agent topic")
	}
	allowed := map[string]bool{agentTopic.Output: true, "documents.html": true}
	for _, item := range agentTopic.Items {
		allowed[item.Output] = true
	}
	out := filepath.Join(t.TempDir(), "site")
	if _, err := Generate(root, out); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	links := regexp.MustCompile(`href="[^"]*(?:AGENTS|SKILL)\.html[^"]*"`)
	err := filepath.WalkDir(out, func(path string, entry fs.DirEntry, err error) error {
		return checkAgentRoute(t, out, allowed, links, path, entry, err)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestNavigationRejectsInvalidOrIncompleteRoutes(t *testing.T) {
	bySource := map[string]document{
		"docs/a.md": {Source: "docs/a.md", Output: "docs/a.html"},
		"docs/b.md": {Source: "docs/b.md", Output: "docs/b.html"},
	}
	tests := []struct {
		name     string
		manifest string
		want     string
	}{
		{"duplicate topic", `{"topics":[{"id":"same","title":"One","items":[{"label":"A","source":"docs/a.md"}]},{"id":"same","title":"Two","items":[{"label":"B","source":"docs/b.md"}]}]}`, "duplicate"},
		{"unsafe topic", `{"topics":[{"id":"../escape","title":"Escape","items":[{"label":"A","source":"docs/a.md"},{"label":"B","source":"docs/b.md"}]}]}`, "invalid"},
		{"unknown source", `{"topics":[{"id":"known","title":"Known","items":[{"label":"A","source":"docs/missing.md"}]}]}`, "unknown document"},
		{"unclassified source", `{"topics":[{"id":"known","title":"Known","items":[{"label":"A","source":"docs/a.md"}]}]}`, "docs/b.md"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeTestFile(t, filepath.Join(root, "docs", "navigation.json"), tc.manifest)
			_, err := loadNavigation(root, bySource)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("loadNavigation error = %v, want text %q", err, tc.want)
			}
		})
	}
}

func checkAgentRoute(t *testing.T, out string, allowed map[string]bool, links *regexp.Regexp, path string, entry fs.DirEntry, walkErr error) error {
	t.Helper()
	if walkErr != nil || entry.IsDir() || filepath.Ext(path) != ".html" {
		return walkErr
	}
	rel, err := filepath.Rel(out, path)
	if err != nil {
		return err
	}
	rel = filepath.ToSlash(rel)
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	route := generatedNavigationRoute(rel, string(data))
	if match := links.FindString(route); match != "" && !allowed[rel] {
		t.Errorf("ordinary route %s exposes contributor/agent document: %s", rel, match)
	}
	return nil
}

func loadProjectNavigation(t *testing.T) (string, map[string]document, []navigationSection) {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	_, bySource, err := loadDocuments(root)
	if err != nil {
		t.Fatal(err)
	}
	sections, err := loadNavigation(root, bySource)
	if err != nil {
		t.Fatalf("loadNavigation: %v", err)
	}
	return root, bySource, sections
}

func generatedNavigationRoute(name, page string) string {
	if name == "index.html" || strings.HasPrefix(name, "topics/") {
		return page
	}
	start := strings.Index(page, `class="document-index"`)
	if start < 0 {
		return ""
	}
	route := page[start:]
	if end := strings.Index(route, "</nav>"); end >= 0 {
		route = route[:end]
	}
	return route
}

func findTestTopic(sections []navigationSection, id string) (navigationSection, bool) {
	for _, section := range sections {
		if section.ID == id {
			return section, true
		}
		if topic, ok := findTestTopic(section.Topics, id); ok {
			return topic, true
		}
	}
	return navigationSection{}, false
}

func readGeneratedPage(t *testing.T, out, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(name)))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(data)
}

func TestNavigationTopicIDsAreStable(t *testing.T) {
	_, _, sections := loadProjectNavigation(t)
	ids := make([]string, 0, len(sections))
	for _, section := range sections {
		ids = append(ids, section.ID)
	}
	want := []string{"getting-started", "publishing", "consuming", "using-git", "operations", "concepts-security", "reference"}
	if !slices.Equal(ids, want) {
		t.Fatalf("primary topics = %q, want %q", ids, want)
	}
}
