// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package docsgen

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// Report counts the artifacts and local links actually generated and crawled.
type Report struct {
	Documents int
	Pages     int
	Links     int
}

// Generate renders the canonical document inventory into outputRoot, rewrites
// project-document links to local HTML, and validates the complete artifact.
func Generate(sourceRoot, outputRoot string) (Report, error) {
	root, out, err := siteRoots(sourceRoot, outputRoot)
	if err != nil {
		return Report{}, err
	}
	if err := checkTerminalFreshness(root); err != nil {
		return Report{}, err
	}
	documents, bySource, err := loadDocuments(root)
	if err != nil {
		return Report{}, err
	}
	navigation, err := loadNavigation(root, bySource)
	if err != nil {
		return Report{}, err
	}
	if err := resetOutput(out); err != nil {
		return Report{}, err
	}
	if err := copyStatic(root, out); err != nil {
		return Report{}, err
	}
	if err := generateLanding(root, out, bySource, navigation); err != nil {
		return Report{}, err
	}
	if err := writeTopics(out, bySource, navigation); err != nil {
		return Report{}, err
	}
	if err := writeDocuments(root, out, documents, bySource, navigation); err != nil {
		return Report{}, err
	}
	if err := writeCatalogue(out, documents, bySource, navigation); err != nil {
		return Report{}, err
	}
	validation, err := Validate(out)
	if err != nil {
		return Report{}, err
	}
	validation.Documents = len(documents)
	return validation, nil
}

func checkTerminalFreshness(root string) error {
	_, err := os.Stat(filepath.Join(root, "docs", "terminal-recording.json"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return RegenerateTerminalDocuments(root, true)
}

func siteRoots(sourceRoot, outputRoot string) (string, string, error) {
	root, err := filepath.Abs(sourceRoot)
	if err != nil {
		return "", "", err
	}
	out, err := filepath.Abs(outputRoot)
	if err != nil {
		return "", "", err
	}
	if root == out || out == string(filepath.Separator) {
		return "", "", fmt.Errorf("output %s must be separate from source %s", out, root)
	}
	return root, out, nil
}

func resetOutput(out string) error {
	if err := os.RemoveAll(out); err != nil {
		return fmt.Errorf("clear generated site: %w", err)
	}
	return os.MkdirAll(out, 0o755)
}

func writeDocuments(root, out string, documents []document, bySource map[string]document, navigation []navigationSection) error {
	for _, doc := range documents {
		page, err := renderDocument(root, doc, bySource, navigation)
		if err != nil {
			return err
		}
		if err := writePage(out, doc.Output, page); err != nil {
			return err
		}
	}
	return nil
}

func writeCatalogue(out string, documents []document, bySource map[string]document, navigation []navigationSection) error {
	catalogue, content := renderCatalogue(documents)
	page, err := renderPage(catalogue, bySource, navigation, content)
	if err != nil {
		return err
	}
	return writePage(out, catalogue.Output, page)
}

func generateLanding(root, out string, documents map[string]document, navigation []navigationSection) error {
	data, err := os.ReadFile(filepath.Join(root, "docs", "index.html"))
	if err != nil {
		return fmt.Errorf("read landing page: %w", err)
	}
	marker := []byte("<!-- GOT_TOPIC_NAVIGATION -->")
	if bytes.Count(data, marker) != 1 {
		return fmt.Errorf("landing page must contain exactly one GOT_TOPIC_NAVIGATION marker")
	}
	data = bytes.Replace(data, marker, []byte(renderLandingNavigation(navigation)), 1)
	page, err := rewritePageLinks(data, "docs/index.html", "index.html", documents)
	if err != nil {
		return fmt.Errorf("rewrite landing page: %w", err)
	}
	return writePage(out, "index.html", page)
}

func writePage(out, name string, data []byte) error {
	path := filepath.Join(out, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	return nil
}

func copyStatic(root, out string) error {
	for _, directory := range []struct{ source, target string }{
		{"docs/assets", "assets"}, {"assets", "assets"}, {"third_party", "third_party"},
	} {
		if err := copyTree(root, out, directory.source, directory.target); err != nil {
			return err
		}
	}
	marker := filepath.Join(root, "docs", ".nojekyll")
	if _, err := os.Stat(marker); err == nil {
		return copyFile(marker, filepath.Join(out, ".nojekyll"))
	} else if !os.IsNotExist(err) {
		return err
	}
	return nil
}

func copyTree(root, out, directory, targetDirectory string) error {
	sourceRoot := filepath.Join(root, filepath.FromSlash(directory))
	if _, err := os.Stat(sourceRoot); os.IsNotExist(err) {
		return nil
	}
	err := filepath.WalkDir(sourceRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(sourceRoot, path)
		if err != nil {
			return err
		}
		return copyFile(path, filepath.Join(out, filepath.FromSlash(targetDirectory), rel))
	})
	if err != nil {
		return fmt.Errorf("copy %s: %w", directory, err)
	}
	return nil
}

func copyFile(source, target string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, input)
	closeErr := output.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}
