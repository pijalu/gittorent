// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package docsgen

import (
	"bytes"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRavenAssetIsAccessibleAndSelfContained(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "assets", "raven.svg"))
	if err != nil {
		t.Fatal(err)
	}
	validateRavenXML(t, data)
	for _, want := range []string{"#282a36", "#f8f8f2", "prefers-color-scheme:dark", "supplied by the got maintainer"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("raven asset lacks %q", want)
		}
	}
	verifyRavenSite(t, root, data)
}

func validateRavenXML(t *testing.T, data []byte) {
	t.Helper()
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var elements []string
	var rootAttrs []xml.Attr
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("raven SVG is not valid XML: %v", err)
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		elements = append(elements, start.Name.Local)
		if start.Name.Local == "svg" {
			rootAttrs = start.Attr
		}
		validateRavenReferences(t, start)
	}
	validateRavenElements(t, elements, rootAttrs)
}

func validateRavenReferences(t *testing.T, start xml.StartElement) {
	t.Helper()
	for _, attr := range start.Attr {
		if (attr.Name.Local == "href" || attr.Name.Local == "src") && !strings.HasPrefix(attr.Value, "#") {
			t.Errorf("raven has non-local reference %s=%q", attr.Name.Local, attr.Value)
		}
	}
}

func validateRavenElements(t *testing.T, elements []string, rootAttrs []xml.Attr) {
	t.Helper()
	for _, element := range []string{"svg", "title", "desc", "style", "path"} {
		if !containsString(elements, element) {
			t.Errorf("raven SVG lacks %s", element)
		}
	}
	attrs := ""
	for _, attr := range rootAttrs {
		attrs += attr.Name.Local + "=" + attr.Value + " "
	}
	for _, want := range []string{"role=img", "aria-labelledby=raven-title raven-description", "viewBox="} {
		if !strings.Contains(attrs, want) {
			t.Errorf("raven root attributes %q lack %q", attrs, want)
		}
	}
}

func verifyRavenSite(t *testing.T, root string, data []byte) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "site")
	if _, err := Generate(root, out); err != nil {
		t.Fatal(err)
	}
	deployed, err := os.ReadFile(filepath.Join(out, "assets", "raven.svg"))
	if err != nil || !bytes.Equal(data, deployed) {
		t.Fatalf("deployed raven differs from local source: %v", err)
	}
	landing := readGeneratedPage(t, out, "index.html")
	for _, want := range []string{
		`rel="icon" type="image/svg+xml" href="assets/raven.svg"`,
		`class="brand-mark" src="assets/raven.svg"`,
		`class="hero-raven" src="assets/raven.svg"`,
		`property="og:image" content="https://pijalu.github.io/got/assets/raven.svg"`,
	} {
		if !strings.Contains(landing, want) {
			t.Errorf("landing page lacks %q", want)
		}
	}
	for _, page := range []string{"README.html", "docs/reference.html", "topics/getting-started.html"} {
		text := readGeneratedPage(t, out, page)
		if !strings.Contains(text, `rel="icon" type="image/svg+xml"`) || !strings.Contains(text, `class="brand-mark"`) {
			t.Errorf("%s lacks favicon or site brand", page)
		}
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
