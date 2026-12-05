// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package docsgen

import (
	"html/template"
	"strings"
)

type breadcrumb struct {
	Title   string
	URL     string
	Current bool
}

func navigationFor(current document, sections []navigationSection) []navigationSection {
	out := make([]navigationSection, len(sections))
	for i, section := range sections {
		out[i] = section
		out[i].URL = relativePath(current.Output, section.Output)
		match, _ := topicFor(current, []navigationSection{section})
		out[i].Current = match != nil
	}
	return out
}

func topicFor(current document, sections []navigationSection) (*navigationSection, *navigationSection) {
	for i := range sections {
		topic := &sections[i]
		if topicMatches(*topic, current) {
			return topic, nil
		}
		for j := range topic.Topics {
			child := &topic.Topics[j]
			if topicMatches(*child, current) {
				return child, topic
			}
		}
	}
	if current.Output == "documents.html" {
		for i := range sections {
			if sections[i].ID == "reference" {
				return &sections[i], nil
			}
		}
	}
	return nil, nil
}

func topicMatches(topic navigationSection, current document) bool {
	if current.Output == topic.Output {
		return true
	}
	for _, item := range topic.Items {
		if item.Output == current.Output {
			return true
		}
	}
	return false
}

func topicNavigation(current document, topic *navigationSection) *navigationSection {
	if topic == nil {
		return nil
	}
	copy := *topic
	copy.Items = make([]navigationItem, len(topic.Items))
	for i, item := range topic.Items {
		item.URL = navigationURL(current.Output, item)
		item.Current = item.Output == current.Output
		copy.Items[i] = item
	}
	return &copy
}

func breadcrumbsFor(current document, sections []navigationSection) []breadcrumb {
	crumbs := []breadcrumb{{Title: "Home", URL: relativePath(current.Output, "index.html")}}
	topic, parent := topicFor(current, sections)
	if parent != nil {
		crumbs = append(crumbs, breadcrumb{Title: parent.Title, URL: relativePath(current.Output, parent.Output)})
	}
	if topic != nil {
		crumbs = append(crumbs, breadcrumb{
			Title: topic.Title, URL: relativePath(current.Output, topic.Output), Current: current.Output == topic.Output,
		})
	}
	if topic == nil || current.Output != topic.Output {
		crumbs = append(crumbs, breadcrumb{Title: current.Title, Current: true})
	}
	return crumbs
}

func writeTopics(out string, documents map[string]document, sections []navigationSection) error {
	return writeTopicPages(out, documents, sections, sections)
}

func writeTopicPages(out string, documents map[string]document, topics, roots []navigationSection) error {
	for _, topic := range topics {
		current := document{
			Source: "docs/navigation.json", Output: topic.Output,
			Title: topic.Title, Kind: "Generated topic index",
		}
		page, err := renderPage(current, documents, roots, renderTopicContent(current, topic))
		if err != nil {
			return err
		}
		if err := writePage(out, topic.Output, page); err != nil {
			return err
		}
		if err := writeTopicPages(out, documents, topic.Topics, roots); err != nil {
			return err
		}
	}
	return nil
}

func renderLandingNavigation(sections []navigationSection) string {
	var out strings.Builder
	for _, section := range sections {
		out.WriteString(`<section class="topic" data-topic="` + template.HTMLEscapeString(section.ID) + `"><div class="wrap">`)
		out.WriteString(`<p class="topic-audience">` + template.HTMLEscapeString(section.Audience) + `</p>`)
		out.WriteString(`<h2><a href="` + template.HTMLEscapeString(section.Output) + `">` + template.HTMLEscapeString(section.Title) + `</a></h2>`)
		out.WriteString(`<p>` + template.HTMLEscapeString(section.Description) + `</p>`)
		renderLandingItems(&out, section.Items)
		renderChildTopicLinks(&out, section.Topics)
		out.WriteString(`</div></section>` + "\n")
	}
	return out.String()
}

func renderLandingItems(out *strings.Builder, items []navigationItem) {
	out.WriteString(`<ul class="topic-links">`)
	for _, item := range items {
		out.WriteString(`<li><a href="` + template.HTMLEscapeString(navigationURL("index.html", item)) + `">` + template.HTMLEscapeString(item.Label) + `</a></li>`)
	}
	out.WriteString(`</ul>`)
}

func renderChildTopicLinks(out *strings.Builder, topics []navigationSection) {
	if len(topics) == 0 {
		return
	}
	out.WriteString(`<ul class="topic-links topic-children">`)
	for _, topic := range topics {
		class := ""
		if topic.Contributor {
			class = ` class="contributor"`
		}
		out.WriteString(`<li` + class + `><a href="` + template.HTMLEscapeString(topic.Output) + `">` + template.HTMLEscapeString(topic.Title) + `</a> — ` + template.HTMLEscapeString(topic.Description) + `</li>`)
	}
	out.WriteString(`</ul>`)
}

func renderTopicContent(current document, topic navigationSection) template.HTML {
	var out strings.Builder
	out.WriteString(`<p class="topic-audience">` + template.HTMLEscapeString(topic.Audience) + `</p>`)
	out.WriteString(`<h1>` + template.HTMLEscapeString(topic.Title) + `</h1>`)
	out.WriteString(`<p class="lead">` + template.HTMLEscapeString(topic.Description) + `</p>`)
	out.WriteString(`<ul class="topic-detail-list">`)
	for _, item := range topic.Items {
		out.WriteString(`<li><a href="` + template.HTMLEscapeString(navigationURL(current.Output, item)) + `">` + template.HTMLEscapeString(item.Label) + `</a>`)
		if item.Description != "" {
			out.WriteString(`<p>` + template.HTMLEscapeString(item.Description) + `</p>`)
		}
		out.WriteString(`</li>`)
	}
	out.WriteString(`</ul>`)
	renderTopicChildren(&out, current, topic.Topics)
	if topic.ID == "reference" {
		out.WriteString(`<p><a href="` + relativePath(current.Output, "documents.html") + `">Open the complete secondary source catalogue</a>.</p>`)
	}
	return template.HTML(out.String())
}

func renderTopicChildren(out *strings.Builder, current document, topics []navigationSection) {
	for _, child := range topics {
		out.WriteString(`<section class="subtopic" data-topic="` + template.HTMLEscapeString(child.ID) + `">`)
		out.WriteString(`<p class="topic-audience">` + template.HTMLEscapeString(child.Audience) + `</p>`)
		out.WriteString(`<h2><a href="` + relativePath(current.Output, child.Output) + `">` + template.HTMLEscapeString(child.Title) + `</a></h2>`)
		out.WriteString(`<p>` + template.HTMLEscapeString(child.Description) + `</p></section>`)
	}
}
