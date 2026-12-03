// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package docsgen

import (
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/net/html"
)

type htmlPage struct {
	ids   map[string]bool
	links []string
}

// Validate crawls every generated HTML page, checks local targets and fragments,
// and rejects links that send project-document readers back to GitHub content.
func Validate(outputRoot string) (Report, error) {
	pages, paths, err := readSitePages(outputRoot)
	if err != nil {
		return Report{}, err
	}
	links, failures := validateSitePages(outputRoot, pages, paths)
	if len(failures) != 0 {
		return Report{}, fmt.Errorf("site validation failed:\n%s", strings.Join(failures, "\n"))
	}
	return Report{Pages: len(pages), Links: links}, nil
}

func readSitePages(outputRoot string) (map[string]htmlPage, []string, error) {
	pages := map[string]htmlPage{}
	var paths []string
	err := filepath.WalkDir(outputRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(entry.Name(), ".html") {
			return err
		}
		page, err := readHTMLPage(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(outputRoot, path)
		if err != nil {
			return err
		}
		pages[filepath.ToSlash(rel)] = page
		paths = append(paths, path)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	sort.Strings(paths)
	return pages, paths, nil
}

func validateSitePages(outputRoot string, pages map[string]htmlPage, paths []string) (int, []string) {
	var failures []string
	links := 0
	for _, source := range paths {
		rel, _ := filepath.Rel(outputRoot, source)
		name := filepath.ToSlash(rel)
		for _, raw := range pages[name].links {
			checked, err := validateLink(outputRoot, name, raw, pages)
			if err != nil {
				failures = append(failures, fmt.Sprintf("%s: %v", name, err))
			}
			if checked {
				links++
			}
		}
	}
	return links, failures
}

func readHTMLPage(path string) (htmlPage, error) {
	file, err := os.Open(path)
	if err != nil {
		return htmlPage{}, err
	}
	defer file.Close()
	root, err := html.Parse(file)
	if err != nil {
		return htmlPage{}, fmt.Errorf("parse %s: %w", path, err)
	}
	page := htmlPage{ids: map[string]bool{}}
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode {
			for _, attr := range node.Attr {
				switch attr.Key {
				case "id":
					page.ids[attr.Val] = true
				case "href", "src":
					page.links = append(page.links, attr.Val)
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
	return page, nil
}

func validateLink(root, from, raw string, pages map[string]htmlPage) (bool, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return false, fmt.Errorf("invalid link %q: %w", raw, err)
	}
	if source, ok := gitHubDocumentPath(u); ok {
		return false, fmt.Errorf("GitHub document-content link to %s is forbidden", source)
	}
	if u.IsAbs() || u.Host != "" {
		return false, nil
	}
	target, err := localTarget(root, from, u.Path)
	if err != nil {
		return true, fmt.Errorf("link %q: %w", raw, err)
	}
	info, err := os.Stat(target)
	if err != nil {
		return true, fmt.Errorf("link %q targets missing %s", raw, displayTarget(root, target))
	}
	if info.IsDir() {
		target = filepath.Join(target, "index.html")
	}
	return validateFragment(root, target, raw, u.Fragment, pages)
}

func validateFragment(root, target, raw, fragment string, pages map[string]htmlPage) (bool, error) {
	if fragment == "" || !strings.HasSuffix(target, ".html") {
		return true, nil
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return true, err
	}
	page, ok := pages[filepath.ToSlash(rel)]
	if !ok || !page.ids[fragment] {
		return true, fmt.Errorf("link %q has no matching fragment in %s", raw, displayTarget(root, target))
	}
	return true, nil
}

func localTarget(root, from, rawPath string) (string, error) {
	path, err := url.PathUnescape(rawPath)
	if err != nil {
		return "", err
	}
	var target string
	switch {
	case path == "":
		target = filepath.Join(root, filepath.FromSlash(from))
	case strings.HasPrefix(path, "/"):
		target = filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(path, "/")))
	default:
		target = filepath.Join(root, filepath.Dir(filepath.FromSlash(from)), filepath.FromSlash(path))
	}
	target = filepath.Clean(target)
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("target escapes generated site")
	}
	return target, nil
}

func displayTarget(root, target string) string {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return target
	}
	return filepath.ToSlash(rel)
}
