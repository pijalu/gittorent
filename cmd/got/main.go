// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Command got publishes Git repositories as signed snapshots distributed over
// torrents, and clones them back through a Git remote helper.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"syscall"

	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/gitx"
	"github.com/pijalu/gittorent/internal/pointer"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/version"
)

const usage = `got - Git Over Torrent

Usage:
  got init    [--repo PATH]                       create the repository signing key
  got publish [--repo PATH] [--pointer PATH]      publish a snapshot and seed it
              [--listen ADDR]
  got serve   [--repo PATH] [--pointer PATH]      re-seed the last publication
              [--listen ADDR]
  got resolve --pointer PATH [--id REPOSITORY]    verify and print the current snapshot
  got clone   --pointer PATH [--] DIRECTORY       clone through the got remote helper
  got version                                     print the build version
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "got: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return errors.New("no command given")
	}
	command, rest := args[0], args[1:]
	switch command {
	case "init":
		return runInit(rest)
	case "publish":
		return runSeedCommand(rest, publish.Publish)
	case "serve":
		return runSeedCommand(rest, publish.Resume)
	case "resolve":
		return runResolve(rest)
	case "clone":
		return runClone(rest)
	case "version", "--version":
		return runVersion(os.Stdout)
	case "help", "-h", "--help":
		fmt.Fprint(os.Stdout, usage)
		return nil
	default:
		fmt.Fprint(os.Stderr, usage)
		return fmt.Errorf("unknown command %q", command)
	}
}

// runVersion prints the build version reported by internal/version.
func runVersion(w io.Writer) error {
	_, err := fmt.Fprintf(w, "got %s\n", version.String())
	return err
}

// seedFlags are shared by publish and serve.
type seedFlags struct {
	repo    string
	pointer string
	listen  string
}

func parseSeedFlags(fs *flag.FlagSet, args []string) (seedFlags, error) {
	var f seedFlags
	fs.StringVar(&f.repo, "repo", ".", "path inside the repository to publish")
	fs.StringVar(&f.pointer, "pointer", "", "pointer file location (default <git-dir>/got/pointer.json)")
	fs.StringVar(&f.listen, "listen", "127.0.0.1:0", "torrent listen address")
	if err := fs.Parse(args); err != nil {
		return f, err
	}
	return f, nil
}

func runInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	repo := fs.String("repo", ".", "path inside the repository to initialise")
	if err := fs.Parse(args); err != nil {
		return err
	}
	runner, err := gitx.New(context.Background())
	if err != nil {
		return err
	}
	opened, err := runner.Open(context.Background(), *repo)
	if err != nil {
		return err
	}
	id, err := publish.Init(opened.GitDir)
	if err != nil {
		return err
	}
	fmt.Printf("repository %s\nkey %s\n", id, filepath.Join(opened.GitDir, "got", publish.KeyPath))
	return nil
}

func runSeedCommand(args []string, run func(context.Context, publish.Options) (*publish.Result, error)) error {
	fs := flag.NewFlagSet("publish", flag.ContinueOnError)
	flags, err := parseSeedFlags(fs, args)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	result, err := run(ctx, publish.Options{
		RepoPath:    flags.repo,
		PointerPath: flags.pointer,
		ListenAddr:  flags.listen,
	})
	if err != nil {
		return err
	}
	defer result.Seeder.Close()
	fmt.Printf("repository %s\nsequence %d\ninfohash %s\npointer %s\nseeders %v\n",
		result.Repository, result.Sequence, result.Descriptor.InfoHash, result.PointerPath, result.Seeder.Addrs())
	fmt.Println("serving; press ctrl-c to stop")
	<-ctx.Done()
	return nil
}

func runResolve(args []string) error {
	fs := flag.NewFlagSet("resolve", flag.ContinueOnError)
	pointerPath := fs.String("pointer", "", "pointer file to resolve")
	repository := fs.String("id", "", "expected repository id")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *pointerPath == "" {
		return errors.New("--pointer is required")
	}
	snap, digest, err := fetch.Resolve(context.Background(), pointer.FileResolver{Path: *pointerPath}, *repository)
	if err != nil {
		return err
	}
	fmt.Printf("repository %s\nsequence %d\ndigest %s\nhead %s %s\n", snap.Repository, snap.Sequence, digest, snap.Head.Ref, snap.Head.OID)
	for _, name := range sortedRefNames(snap.Refs) {
		fmt.Printf("ref %s %s\n", name, snap.Refs[name])
	}
	for _, artifact := range snap.Artifacts {
		fmt.Printf("artifact %s %s %d bytes\n", artifact.InfoHash, artifact.SHA256, artifact.Size)
	}
	return nil
}

func runClone(args []string) error {
	fs := flag.NewFlagSet("clone", flag.ContinueOnError)
	pointerPath := fs.String("pointer", "", "pointer file to clone from")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *pointerPath == "" {
		return errors.New("--pointer is required")
	}
	target := fs.Arg(0)
	if target == "" {
		return errors.New("clone requires a target directory")
	}
	abs, err := filepath.Abs(*pointerPath)
	if err != nil {
		return fmt.Errorf("resolve pointer path: %w", err)
	}
	cacheRoot, err := fetch.DefaultCacheRoot()
	if err != nil {
		return err
	}
	helperDir, err := helperInstallDir()
	if err != nil {
		return err
	}
	cmd := exec.Command("git", "clone", "got::"+abs, target)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	cmd.Env = append(os.Environ(),
		"PATH="+helperDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GOT_CACHE="+cacheRoot,
		"GIT_TERMINAL_PROMPT=0",
	)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git clone got::%s: %w", abs, err)
	}
	return nil
}

// helperInstallDir finds the directory holding git-remote-got so a clone works
// without a global install.
func helperInstallDir() (string, error) {
	if path, err := exec.LookPath("git-remote-got"); err == nil {
		return filepath.Dir(path), nil
	}
	self, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate got executable: %w", err)
	}
	dir := filepath.Dir(self)
	if _, err := os.Stat(filepath.Join(dir, "git-remote-got")); err != nil {
		return "", fmt.Errorf("git-remote-got not found next to got in %s; run `make build` first", dir)
	}
	return dir, nil
}

func sortedRefNames(refs map[string]string) []string {
	names := make([]string, 0, len(refs))
	for name := range refs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
