// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Command gotdocs builds and validates the project's complete static manual.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/pijalu/gittorent/internal/docsgen"
)

func main() {
	source := flag.String("source", ".", "project checkout containing the canonical documents")
	output := flag.String("output", "dist/site", "directory for the generated GitHub Pages artifact")
	flag.Parse()
	report, err := docsgen.Generate(*source, *output)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gotdocs:", err)
		os.Exit(1)
	}
	fmt.Printf("site: %d documents, %d HTML pages, %d local links checked\n",
		report.Documents, report.Pages, report.Links)
}
