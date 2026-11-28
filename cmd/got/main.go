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
	"strings"
	"syscall"
	"time"

	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/gitengine"
	"github.com/pijalu/gittorent/internal/gitlocal"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/pointer"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/swarm"
	"github.com/pijalu/gittorent/internal/version"
)

const usage = `got - Git Over Torrent

Usage:
  got init    [--repo PATH] [--branch NAME] [--bare] create a repository here if needed
              [--user "Name <email>"]              and the repository signing key
  got publish [--repo PATH] [--pointer PATH]      publish a snapshot and seed it
              [--listen ADDR] [--bootstrap NODES] [--no-announce] [--offline]
  got serve   [--repo PATH] [--pointer PATH]      re-seed the last publication
              [--listen ADDR] [--bootstrap NODES] [--no-announce] [--offline]
  got seed    [--cache DIR]                       serve and announce everything
              [--listen ADDR] [--bootstrap NODES] [--no-announce] [--offline]
                                                  the cache holds (you become a peer)
  got resolve --pointer PATH [--id REPOSITORY]    verify and print the current snapshot
  got resolve --magnet URI [--id REPOSITORY]      same, resolving a magnet link
  got resolve --id got1…                          same, resolving a repository name only
  got resolve … [--peer ADDRS]                    dial explicit peers instead of discovering
  got clone   --pointer PATH [--] DIRECTORY       clone through the got remote helper
  got clone   --magnet URI [--] DIRECTORY         same, from a magnet link
  got clone   --id got1… [--] DIRECTORY           same, from the name alone (DHT)
  got clone   got1… DIRECTORY                     same, with the name as the first argument
  got pull    [--repo PATH]                       update a clone to the newest snapshot
  got pull    [--pointer PATH | --magnet URI | --id got1…]  update from an explicit locator
  got version                                     print the build version

Local Git commands (in-process through go-git, no git binary needed):
` + localUsage + `
Help:
  got help                this text
  got help COMMAND        what one command does, its flags and its arguments
  got COMMAND --help      the same, without the help subcommand

A normal Git workflow needs nothing but this binary:
  got init --user "You <you@example.com>"
  got add . && got commit -m "first commit"
  got branch topic && got checkout topic && got log --oneline && got diff
  got tag -m "release" v1 && got publish --pointer /tmp/pointer.json
  got clone --pointer /tmp/pointer.json ./copy        # or --magnet URI, or --id got1…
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
	// `got COMMAND --help` and `got COMMAND -h` answer with that command's topic
	// instead of letting the flag package print a bare list of flag defaults.
	if wantsHelp(rest) {
		return printCommandHelp(os.Stdout, command)
	}
	return dispatch(command, rest)
}

// newFlagSet is the flag set every got command parses with. ContinueOnError
// keeps the error in our hands, and the output is silenced so a single failure
// prints one message: the flag package's own "Usage of add:" dump is a second,
// louder error that says less. `got help COMMAND` is where the flags live.
func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

// dispatch routes one command name to its implementation.
func dispatch(command string, rest []string) error {
	switch command {
	case "init":
		return runInit(rest)
	case "add", "status", "commit", "log", "diff", "show", "branch", "checkout", "switch", "tag", "merge", "remote":
		return runLocal(command, rest)
	case "publish":
		return runSeedCommand(rest, publish.Publish)
	case "serve":
		return runSeedCommand(rest, publish.Resume)
	case "seed":
		return runSeedCache(rest)
	case "resolve":
		return runResolve(rest)
	case "clone":
		return runClone(rest)
	case "pull":
		return runPull(rest)
	case "version", "--version":
		return runVersion(os.Stdout)
	case "help", "-h", "--help":
		return runHelp(rest)
	default:
		fmt.Fprint(os.Stderr, usage)
		return errorfNoSuchCommand(command)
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
	dht     dhtFlags
}

func parseSeedFlags(fs *flag.FlagSet, args []string) (seedFlags, error) {
	var f seedFlags
	fs.StringVar(&f.repo, "repo", ".", "path inside the repository to publish")
	fs.StringVar(&f.pointer, "pointer", "", "pointer file location (default <git-dir>/got/pointer.json)")
	fs.StringVar(&f.listen, "listen", "127.0.0.1:0", "torrent listen address")
	f.dht.register(fs, true)
	if err := fs.Parse(args); err != nil {
		return f, err
	}
	return f, nil
}

func runInit(args []string) error {
	fs := newFlagSet("init")
	repo := fs.String("repo", ".", "path to initialise")
	branch := fs.String("branch", "main", "default branch when a repository is created here")
	bare := fs.Bool("bare", false, "create a bare repository (no worktree)")
	user := fs.String("user", "", "identity to record in the repository, as \"Name <email>\"")
	if err := fs.Parse(args); err != nil {
		return err
	}
	// init is the one command that has to work on a directory that is not a
	// repository yet: create it through the go-git backend when it is missing, and
	// leave the publisher key setup below as the second half of the same command.
	created, err := gitlocal.CreateIfMissing(*repo, gitlocal.InitOptions{Bare: *bare, DefaultBranch: *branch})
	if err != nil {
		return err
	}
	if err := recordIdentity(created, *user); err != nil {
		return err
	}
	return initPublisherKey(created.Path())
}

// recordIdentity writes the --user identity into the repository config, which is
// what makes the next `got commit` attributable without an environment variable.
func recordIdentity(repo *gitlocal.Repo, user string) error {
	sig, err := parseSignature(user)
	if err != nil || sig == nil {
		return err
	}
	return repo.SetIdentity(sig.Name, sig.Email)
}

// initPublisherKey mints the repository signing key `got publish` needs, and
// reports both the repository ID and where the key lives. The selected engine
// resolves the git dir, because that is the path the key's location is defined
// against — the same answer whether git is installed or not.
func initPublisherKey(repoPath string) error {
	ctx := context.Background()
	runner, err := gitengine.Open(ctx)
	if err != nil {
		return err
	}
	opened, err := runner.Open(ctx, repoPath)
	if err != nil {
		return err
	}
	id, err := publish.Init(opened.GitDir())
	if err != nil {
		return err
	}
	fmt.Printf("repository %s\nkey %s\n", id, filepath.Join(opened.GitDir(), "got", publish.KeyPath))
	return nil
}

func runSeedCommand(args []string, run func(context.Context, publish.Options) (*publish.Result, error)) error {
	fs := newFlagSet("publish")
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
	stopDiscovery, err := startDiscovery(ctx, result, flags.repo, &flags.dht)
	if err != nil {
		return err
	}
	defer stopDiscovery()
	fmt.Printf("repository %s\nsequence %d\nchunks %d (new %d, already staged %d)\ninfohash %s\nmagnet %s\npointer %s\nseeders %v\n",
		result.Repository, result.Sequence, len(result.Chunks), result.NewChunkCount(), result.ReusedChunks,
		result.SnapshotArtifact.InfoHash, result.Magnet, result.PointerPath,
		result.Seeder.Addrs())
	fmt.Println("serving; press ctrl-c to stop")
	watchUploads(ctx, []uploads{result.Seeder})
	<-ctx.Done()
	return nil
}

func runResolve(args []string) error {
	fs := newFlagSet("resolve")
	pointerPath := fs.String("pointer", "", "pointer file to resolve")
	magnetURI := fs.String("magnet", "", "magnet link to resolve")
	repository := fs.String("id", "", "expected repository id")
	timeout := fs.Duration("timeout", 0, "bound on a magnet resolution (default 2m)")
	var flags dhtFlags
	flags.register(fs, false)
	if err := fs.Parse(args); err != nil {
		return err
	}
	source, err := resolverFor(*pointerPath, *magnetURI, *repository, &flags, *timeout)
	if err != nil {
		return err
	}
	defer fetch.CloseSource(source)
	resolved, err := fetch.Resolve(context.Background(), source, *repository)
	if err != nil {
		return err
	}
	snap, digest := resolved.Snapshot, resolved.Digest
	fmt.Printf("repository %s\nsequence %d\ndigest %s\nhead %s %s\ncached %t\n",
		snap.Repository, snap.Sequence, digest, snap.Head.Ref, snap.Head.OID, resolved.Cached)
	for _, name := range sortedRefNames(snap.Refs) {
		fmt.Printf("ref %s %s\n", name, snap.Refs[name])
	}
	for _, artifact := range snap.Artifacts {
		fmt.Printf("artifact %s %s %d bytes\n", artifact.InfoHash, artifact.SHA256, artifact.Size)
	}
	return nil
}

func runClone(args []string) error {
	fs := newFlagSet("clone")
	pointerPath := fs.String("pointer", "", "pointer file to clone from")
	magnetURI := fs.String("magnet", "", "magnet link to clone from")
	repoID := fs.String("id", "", "repository id to resolve through the DHT")
	var flags dhtFlags
	flags.register(fs, false)
	if err := fs.Parse(flagsBeforeArgs(fs, args)); err != nil {
		return err
	}
	location, target, err := cloneLocation(*pointerPath, *magnetURI, *repoID, fs.Args())
	if err != nil {
		return err
	}
	cacheRoot, err := fetch.DefaultCacheRoot()
	if err != nil {
		return err
	}
	if _, err := exec.LookPath("git"); err != nil {
		// No canonical git: fetch the verified mirror and build the working copy
		// from it with the local backend, so cloning a snapshot is a base feature.
		return cloneWithoutGit(*pointerPath, *magnetURI, *repoID, location, target, cacheRoot, &flags)
	}
	helperDir, err := helperInstallDir()
	if err != nil {
		return err
	}
	cmd := exec.Command("git", "clone", "got::"+location, target)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	cmd.Env = append(os.Environ(),
		"PATH="+helperDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GOT_CACHE="+cacheRoot,
		"GIT_TERMINAL_PROMPT=0",
	)
	// The helper is a child process, so discovery settings travel in its
	// environment: whatever the user passed on the command line wins over
	// whatever the shell exported.
	if flags.offline {
		cmd.Env = append(cmd.Env, "GOT_DHT=off")
	} else if flags.bootstrap != "" {
		cmd.Env = append(cmd.Env, "GOT_DHT_BOOTSTRAP="+flags.bootstrap)
	}
	if hints := flags.peerHints(); len(hints) > 0 {
		cmd.Env = append(cmd.Env, swarm.EnvPeers+"="+strings.Join(hints, ","))
	}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git clone got::%s: %w", location, err)
	}
	return nil
}

// cloneLocation turns the location flags into the single "got::" payload: an
// absolute pointer path, a magnet URI that carries everything else, or a
// repository ID that only the DHT can turn into bytes.
func cloneLocation(pointerPath, magnetURI, repoID string, rest []string) (location, target string, err error) {
	repoID, rest = positionalRepoID(pointerPath, magnetURI, repoID, rest)
	if len(rest) == 0 || rest[0] == "" {
		return "", "", errors.New("clone requires a target directory")
	}
	location, err = locationFor(pointerPath, magnetURI, repoID)
	return location, rest[0], err
}

// positionalRepoID lifts a leading `got1…` argument into the id slot, which is
// what makes `got clone got1… DIR` work.
func positionalRepoID(pointerPath, magnetURI, repoID string, rest []string) (string, []string) {
	flagsGiven := pointerPath != "" || magnetURI != "" || repoID != ""
	if flagsGiven || len(rest) == 0 || !strings.HasPrefix(rest[0], "got1") {
		return repoID, rest
	}
	return rest[0], rest[1:]
}

// locationFor turns exactly one locator flag into the "got::" payload.
func locationFor(pointerPath, magnetURI, repoID string) (string, error) {
	switch {
	case countNonEmpty(repoID, pointerPath, magnetURI) != 1:
		return "", errors.New("give exactly one of --id, --pointer or --magnet")
	case repoID != "":
		if _, err := identity.ParseRepoID(repoID); err != nil {
			return "", err
		}
		return repoID, nil
	case magnetURI != "":
		uri := bareMagnet(magnetURI)
		if _, err := magnet.Parse(uri); err != nil {
			return "", err
		}
		return uri, nil
	default:
		abs, err := filepath.Abs(pointerPath)
		if err != nil {
			return "", fmt.Errorf("resolve pointer path: %w", err)
		}
		return abs, nil
	}
}

// countNonEmpty counts the locators a caller supplied.
func countNonEmpty(values ...string) int {
	count := 0
	for _, value := range values {
		if value != "" {
			count++
		}
	}
	return count
}

// bareMagnet accepts a magnet link with or without the "got::" remote prefix, so
// the same string works in `git clone got::magnet:...` and in the flags.
func bareMagnet(uri string) string {
	return strings.TrimPrefix(uri, "got::")
}

// resolverFor builds the resolver the location flags name, so `got resolve`
// accepts the same three forms as `got clone`.
func resolverFor(pointerPath, magnetURI, repoID string, flags *dhtFlags, timeout time.Duration) (fetch.Source, error) {
	switch {
	case repoID != "" && (pointerPath != "" || magnetURI != ""):
		return nil, errors.New("give either --id, --pointer or --magnet")
	case repoID != "":
		resolver, err := dhtSource(repoID, flags, timeout)
		if err != nil {
			return nil, err
		}
		// The node lives as long as the command; the process owns the socket.
		return resolver, nil
	case pointerPath != "" && magnetURI != "":
		return nil, errors.New("give either --pointer or --magnet, not both")
	case magnetURI != "":
		cacheRoot, err := fetch.DefaultCacheRoot()
		if err != nil {
			return nil, err
		}
		return magnet.NewSource(bareMagnet(magnetURI), cacheRoot, timeout)
	case pointerPath != "":
		return pointer.FileResolver{Path: pointerPath}, nil
	default:
		return nil, errors.New("--pointer or --magnet is required")
	}
}

// helperInstallDir finds the directory holding git-remote-got so a clone works
// without a global install. The binary sitting next to this `got` wins: got and
// its helper are one protocol implementation, and picking a stale copy from PATH
// would silently mix two versions of it.
func helperInstallDir() (string, error) {
	self, err := os.Executable()
	if err == nil {
		dir := filepath.Dir(self)
		if _, statErr := os.Stat(filepath.Join(dir, "git-remote-got")); statErr == nil {
			return dir, nil
		}
	}
	if path, lookErr := exec.LookPath("git-remote-got"); lookErr == nil {
		return filepath.Dir(path), nil
	}
	if err != nil {
		return "", fmt.Errorf("locate got executable: %w", err)
	}
	dir := filepath.Dir(os.Args[0])
	return "", fmt.Errorf("git-remote-got not found next to got in %s or on PATH; run `make build` or `make install` first", dir)
}

func sortedRefNames(refs map[string]string) []string {
	names := make([]string, 0, len(refs))
	for name := range refs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// flagsBeforeArgs reorders a command line so the flag package sees every flag.
//
// The flag package stops at the first positional argument, so the natural
// `got clone <repoID> DIR --peer ADDR` would silently ignore --peer — "silently"
// being the problem, because the user asked for something and got a different
// transfer. this moves flag tokens (and their values, when the flag takes one)
// ahead of the positionals, leaving the order of positionals untouched.
func flagsBeforeArgs(fs *flag.FlagSet, args []string) []string {
	flags := make([]string, 0, len(args))
	positional := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !isFlagToken(arg) {
			positional = append(positional, arg)
			continue
		}
		flags = append(flags, arg)
		if takesValue(fs, arg) && i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	return append(flags, positional...)
}

// isFlagToken reports whether an argument is a flag rather than a value.
func isFlagToken(arg string) bool {
	return len(arg) > 1 && arg[0] == '-' && arg != "--"
}

// takesValue reports whether a flag token needs the following argument, which is
// exactly the non-boolean flags without an inline "=value".
func takesValue(fs *flag.FlagSet, token string) bool {
	if strings.Contains(token, "=") {
		return false
	}
	name := strings.TrimLeft(token, "-")
	defined := fs.Lookup(name)
	if defined == nil {
		return false
	}
	boolean, ok := defined.Value.(interface{ IsBoolFlag() bool })
	return !ok || !boolean.IsBoolFlag()
}
