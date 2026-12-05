// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Command gotdocs builds the static manual and maintains its real terminal examples.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/pijalu/got/internal/docsgen"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "gotdocs:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "record":
			return recordTerminals(args[1:])
		case "terminals":
			return regenerateTerminals(args[1:])
		}
	}
	return generateSite(args)
}

func generateSite(args []string) error {
	flags := flag.NewFlagSet("gotdocs", flag.ContinueOnError)
	source := flags.String("source", ".", "project checkout containing the canonical documents")
	output := flags.String("output", "dist/site", "directory for the generated GitHub Pages artifact")
	if err := flags.Parse(args); err != nil {
		return err
	}
	report, err := docsgen.Generate(*source, *output)
	if err != nil {
		return err
	}
	fmt.Printf("site: %d documents, %d HTML pages, %d local links checked\n", report.Documents, report.Pages, report.Links)
	return nil
}

func recordTerminals(args []string) error {
	flags := flag.NewFlagSet("gotdocs record", flag.ContinueOnError)
	work := flags.String("work", "", "empty directory for isolated repositories, caches, and daemon state")
	bin := flags.String("bin", "bin", "directory containing got and git-remote-got")
	output := flags.String("output", "docs/terminal-recording.json", "recording JSON to write or verify")
	check := flags.Bool("check", false, "replay and compare with the checked-in recording rather than overwrite it")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *work == "" {
		return fmt.Errorf("record requires an empty -work directory")
	}
	recording, err := docsgen.RecordTerminals(*work, *bin)
	if err != nil {
		return err
	}
	if *check {
		recorded, err := docsgen.ReadTerminalRecording(*output)
		if err != nil {
			return err
		}
		if err := docsgen.CompareTerminalRecordings(recorded, recording); err != nil {
			return err
		}
		fmt.Printf("terminal replay: %d real executions match %s\n", len(recording.Events), *output)
		return nil
	}
	if err := docsgen.WriteTerminalRecording(*output, recording); err != nil {
		return err
	}
	fmt.Printf("terminal recording: %d real executions written to %s\n", len(recording.Events), *output)
	return nil
}

func regenerateTerminals(args []string) error {
	flags := flag.NewFlagSet("gotdocs terminals", flag.ContinueOnError)
	source := flags.String("source", ".", "project checkout containing terminal sources")
	check := flags.Bool("check", false, "fail rather than rewrite stale generated terminal blocks")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if err := docsgen.RegenerateTerminalDocuments(*source, *check); err != nil {
		return err
	}
	if *check {
		fmt.Println("terminal documentation: fresh")
	} else {
		fmt.Println("terminal documentation: regenerated")
	}
	return nil
}
