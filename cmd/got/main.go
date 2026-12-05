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
	"runtime"
	"sort"
	"strings"
	"syscall"

	"github.com/pijalu/got/internal/daemon"
	"github.com/pijalu/got/internal/fetch"
	"github.com/pijalu/got/internal/gitengine"
	"github.com/pijalu/got/internal/gitlocal"
	"github.com/pijalu/got/internal/logx"
	"github.com/pijalu/got/internal/publish"
	"github.com/pijalu/got/internal/source"
	"github.com/pijalu/got/internal/swarm"
	"github.com/pijalu/got/internal/version"
)

const usage = `got - Git Over Torrent

Usage:
  got init    [--repo PATH] [--branch NAME] [--bare] create a repository here if needed
                [--user "Name <email>"]                  and its ML-DSA-87 signing key
  got publish [--repo PATH] [--pointer PATH]      publish a snapshot and seed it
              [--listen ADDR] [--torrent PATH] [--bootstrap NODES] [--no-announce] [--offline]
  got serve   [--repo PATH] [--pointer PATH]      re-seed every recorded publication
              [--listen ADDR] [--torrent PATH] [--bootstrap NODES] [--no-announce] [--offline]
  got seed    [--cache DIR]                       serve and announce everything
              [--listen ADDR] [--bootstrap NODES] [--no-announce] [--offline]
                                                  the cache holds (you become a peer)
  got resolve --pointer PATH [--id REPOSITORY]    verify and print the current snapshot
  got resolve --magnet URI [--id REPOSITORY]      same, resolving a magnet link
  got resolve --packed gotp1:…                    same, from a short shareable link
  got resolve --torrent FILE.torrent              same, from a .torrent file
  got resolve --id got1…                          same, resolving a repository name only
  got resolve … [--peer ADDRS]                    dial explicit peers instead of discovering
  got clone   --pointer PATH [--] [DIRECTORY]     clone through the got remote helper
  got clone   --magnet URI [--] [DIRECTORY]       same, from a magnet link
  got clone   gotp1:… [DIRECTORY]                 same, from a short link (paste-friendly)
  got clone   --torrent FILE.torrent [DIRECTORY]  same, from a .torrent file
  got clone   --id got1… [--] [DIRECTORY]         same, from the name alone (DHT)
  got clone   got1… [DIRECTORY]                   same, with the name as the first argument
                                                  DIRECTORY defaults to the validated got1 ID
  got pull    [--repo PATH]                       update a clone to the newest snapshot
  got pull    [--pointer PATH | --magnet URI | --packed gotp1:… | --torrent FILE | --id got1…]
                                                  update from an explicit locator
  got pull    --follow                            follow the newest publication of the origin
  got push    [ARGS…]                             git push through the got remote helper
  got cache   info | prune [--keep N] [--dry-run] inspect the cache, drop unreferenced packs
  got daemon  start [--foreground]                 seed everything got knows
              stop | status [--json] | statistics [--json]
              repo add/list/show/remove/rescan     manage what the daemon seeds
              jobs list/show/cancel/watch          follow the daemon's work
  got version                                     print the build version

Daemon policy flags (--daemon, --no-daemon, --daemon-endpoint,
--daemon-state-dir) apply to init, clone, pull, publish, serve, and seed:
--no-daemon runs the command directly, without starting or contacting a daemon.

Tracker flags (--tracker, --tracker-list, --no-tracker) apply to resolve, clone,
pull, publish, serve, seed, and daemon start. The default is a daily-refreshed
public trackers_best list with cached and embedded fallbacks.

Diagnostics:
  got -v    COMMAND [ARGS…]                         info: connections, transfers, daemon starts
  got -vv   COMMAND [ARGS…]                         debug: endpoints and lifecycle detail
  got -vvv  COMMAND [ARGS…]                         trace: fine-grained client/protocol detail
  got --verbose --verbose COMMAND [ARGS…]            long flags are cumulative too

Local Git commands (in-process through go-git, no git binary needed):
` + localUsage + `
Help:
  got help                this text
  got help COMMAND        what one command does, its flags and its arguments
  got COMMAND --help      the same, without the help subcommand

A normal Git workflow needs nothing but this binary and your existing Git identity:
  got init
  got add . && got commit -m "first commit"
  got branch topic && got checkout topic && got log --oneline && got diff
  got tag -m "release" v1 && got publish
  got clone gotp1:…                                  # use the complete printed share token
  cd got1…                                           # the full inferred directory clone prints
  got pull                                            # in the clone; --merge if it diverged
  got rebase                                          # replay your commits onto the snapshot

Use --user only for an explicit repository-local identity override. Pointer, torrent,
repository, discovery, and listener overrides are documented in the command help.
Diagnostics default to errors/warnings. Repeat -v or --verbose for info, debug, then trace.
For got push, put diagnostics flags before push; flags after it belong to canonical Git.
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "got: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	logx.ResetVerbosity()
	args = consumeLeadingVerbosity(args)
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
	registerVerbosityFlags(fs)
	return fs
}

// dispatch routes one command name to its implementation. Most commands sit
// in a name-to-handler table; the multi-name families (local Git plumbing,
// version/help aliases) stay switch-based so their aliases read as a list.
func dispatch(command string, rest []string) error {
	if run, ok := dispatchTable()[command]; ok {
		return run(rest)
	}
	switch command {
	case "add", "status", "commit", "log", "diff", "show", "branch", "checkout", "switch", "tag", "merge", "rebase", "remote":
		return runLocal(command, rest)
	case "version", "--version":
		return runVersion(os.Stdout)
	case "help", "-h", "--help":
		return runHelp(rest)
	default:
		fmt.Fprint(os.Stderr, usage)
		return errorfNoSuchCommand(command)
	}
}

// dispatchTable maps one command name to its runner.
func dispatchTable() map[string]func([]string) error {
	return map[string]func([]string) error{
		"init":    runInit,
		"publish": func(args []string) error { return runSeedCommand(args, publish.Publish) },
		"serve":   func(args []string) error { return runSeedCommand(args, publish.Resume) },
		"seed":    runSeedCache,
		"resolve": runResolve,
		"clone":   runClone,
		"pull":    runPull,
		"push":    runPush,
		"cache":   runCache,
		"daemon":  runDaemon,
	}
}

// runVersion prints the build version reported by internal/version.
func runVersion(w io.Writer) error {
	_, err := fmt.Fprintf(w, "got %s\n", version.String())
	return err
}

// seedFlags are shared by publish and serve.
type seedFlags struct {
	repo       string
	pointer    string
	listen     string
	torrent    string
	chunkBytes string
	limits     limitFlags
	dht        dhtFlags
	daemon     daemonFlags
	trackers   trackerFlags
}

func parseSeedFlags(fs *flag.FlagSet, args []string) (seedFlags, error) {
	var f seedFlags
	fs.StringVar(&f.repo, "repo", ".", "path inside the repository to publish")
	fs.StringVar(&f.pointer, "pointer", "", "pointer file location (default <git-dir>/got/pointer.json)")
	fs.StringVar(&f.listen, "listen", ":0", "torrent listen address (empty host accepts every interface)")
	fs.StringVar(&f.torrent, "torrent", "", "also write the publication as a .torrent file at this path")
	fs.StringVar(&f.chunkBytes, "chunk-bytes", "",
		"chunk size to aim for, e.g. 256k or 2M (default 512k, or GOT_CHUNK_BYTES)")
	f.limits.register(fs)
	f.dht.register(fs, true)
	f.trackers.register(fs)
	f.daemon.register(fs)
	if err := fs.Parse(args); err != nil {
		return f, err
	}
	return f, nil
}

// seedCommandDaemonSettings resolves the daemon policy the publish/serve flag
// set carries, so both commands reject a forbidden combination up front.
func seedCommandDaemonSettings(flags seedFlags) (daemon.Settings, error) {
	return flags.daemon.settings()
}

func runInit(args []string) error {
	fs := newFlagSet("init")
	repo := fs.String("repo", ".", "path to initialise")
	branch := fs.String("branch", "main", "default branch when a repository is created here")
	bare := fs.Bool("bare", false, "create a bare repository (no worktree)")
	user := fs.String("user", "", "identity to record in the repository, as \"Name <email>\"")
	var daemonPolicy daemonFlags
	daemonPolicy.register(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	// Validate the daemon policy before anything is created: a combination
	// the control plane forbids is a usage error, not a half-done init.
	settings, err := daemonPolicy.settings()
	if err != nil {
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
	gitDir, err := initPublisherKey(created.Path())
	if err != nil {
		return err
	}
	// init registers only: the repository joins the daemon's registry so a
	// later publish seeds without re-registering, but nothing is signed or
	// published by init itself. The registered source is the git dir, where
	// got's records live — a working copy's path holds none of them.
	registerWithDaemon(settings, gitDir, "init")
	return nil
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
// against — the same answer whether git is installed or not. The git dir is
// also what the daemon must register: it is where got's records live.
func initPublisherKey(repoPath string) (string, error) {
	ctx := context.Background()
	runner, err := gitengine.Open(ctx)
	if err != nil {
		return "", err
	}
	opened, err := runner.Open(ctx, repoPath)
	if err != nil {
		return "", err
	}
	id, err := publish.Init(opened.GitDir())
	if err != nil {
		return "", err
	}
	fmt.Printf("repository %s\nkey %s\n", id, publish.KeyFilePath(opened.GitDir()))
	return opened.GitDir(), nil
}

// registerWithDaemon runs the automatic registration hook for one finished
// got command, under the policy the command's daemon flags resolved to.
// Registration failure never fails the command: the transfer or
// publication already succeeded, and the CLI must only avoid claiming a
// seed it does not have — so it warns, loudly and with the cause, instead.
func registerWithDaemon(settings daemon.Settings, path, command string) {
	if err := daemon.RegisterAfterCommandSettings(settings, path, func(msg string) { warnf("daemon registration after %s: %s", command, msg) }); err != nil {
		warnf("daemon registration after %s failed: %v", command, err)
	}
}

// resolvePublishTrackers is the publish-side tracker resolution: the tier set
// the publication carries and the flat list the output line prints. Both come
// from the same flags, so a bad URL fails once, before any staging starts.
func resolvePublishTrackers(ctx context.Context, trackers *trackerFlags, cacheRoot string) ([][]string, []string, bool, error) {
	selection, err := trackers.selection(ctx, cacheRoot)
	if err != nil {
		return nil, nil, false, err
	}
	if selection.Warning != nil {
		warnf("%v; using %s", selection.Warning, selection.Source)
	}
	return selection.Tiers, flattenTrackerTiers(selection.Tiers), selection.Disabled, nil
}

func resolveSeedTrackers(ctx context.Context, trackers *trackerFlags) ([][]string, []string, bool, error) {
	cacheRoot, err := fetch.DefaultCacheRoot()
	if err != nil {
		return nil, nil, false, err
	}
	tiers, list, disabled, err := resolvePublishTrackers(ctx, trackers, cacheRoot)
	if err != nil {
		return nil, nil, false, err
	}
	// The automatic daemon handoff must inherit the same explicit choice.
	if err := trackers.applyEnv(); err != nil {
		return nil, nil, false, fmt.Errorf("apply tracker flags: %w", err)
	}
	return tiers, list, disabled, nil
}

// reportPublishResult prints what a finished publication produced. The
// shareable line comes first, before discovery even starts dialing: it is
// the answer to "how do I let someone else clone this?", and a 160-character
// link is short enough to paste anywhere. The rest of the output is
// diagnostic, one `key value` line at a time.
func reportPublishResult(result *publish.Result, trackerList []string) {
	// A ref this publication rewrites (a rebase, an amend) is the one move an
	// existing clone cannot fast-forward to; say so before anything else, so
	// the publisher knows to tell consumers about `got pull --merge`.
	for _, ref := range result.RewrittenRefs {
		warnf("ref %s moved without a fast-forward in sequence %d: clones that hold the previous publication cannot fast-forward to this one; they will need 'got pull --merge' (or a re-clone)",
			ref, result.Sequence)
	}
	fmt.Printf("share %s\nrepository %s\nsequence %d\nchunks %d (new %d, already staged %d)\ninfohash %s\nmagnet %s\npointer %s\nseeders %v\n",
		result.Packed, result.Repository, result.Sequence, len(result.Chunks), result.NewChunkCount(),
		result.ReusedChunks, result.SnapshotArtifact.InfoHash, result.Magnet, result.PointerPath,
		result.Seeder.Addrs())
	// One line per tracker the publication names, parseable like every other
	// `key value` line — a publisher confirms at a glance where the swarm
	// also lives (plan/tracker.md §5).
	for _, url := range trackerList {
		fmt.Printf("tracker %s\n", url)
	}
}

func runSeedCommand(args []string, run func(context.Context, publish.Options) (*publish.Result, error)) error {
	fs := newFlagSet("publish")
	flags, err := parseSeedFlags(fs, args)
	if err != nil {
		return err
	}
	// The daemon policy validates before any staging starts: a bypass with a
	// remote endpoint, or any other forbidden combination, is a usage error
	// rather than a half-published repository.
	daemonSettings, err := seedCommandDaemonSettings(flags)
	if err != nil {
		return err
	}
	limits, err := flags.limits.resolve()
	if err != nil {
		return err
	}
	chunkBytes, err := resolveChunkBytes(flags.chunkBytes)
	if err != nil {
		return err
	}
	// Trackers resolve before any staging starts: a bad URL or explicit list is
	// a usage error, never a half-published repository. The default list's
	// refresh is bounded and falls back to cache/embedded data.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	trackerTiers, trackerList, noTrackers, err := resolveSeedTrackers(ctx, &flags.trackers)
	if err != nil {
		return err
	}

	result, err := run(ctx, publish.Options{
		RepoPath:    flags.repo,
		PointerPath: flags.pointer,
		ListenAddr:  flags.listen,
		TorrentPath: flags.torrent,
		Limits:      limits,
		ChunkBytes:  chunkBytes,
		Trackers:    trackerTiers,
		NoTrackers:  noTrackers,
		NoAnnounce:  !flags.dht.announcing(),
		Warn:        warn,
	})
	if err != nil {
		return err
	}
	defer result.Seeder.Close()
	// The publication's data is staged and verified: the daemon now holds a
	// durable seed for it, so it keeps serving after this command exits.
	// The foreground seeder below stays until Ctrl-C; the ordering
	// stage → verify → seed → pointer-last is publish's own and unchanged.
	// The daemon registers the git dir — where the staged bytes live — not
	// the working-copy path the command was given.
	registerWithDaemon(daemonSettings, result.GitDir, "publish")
	reportPublishResult(result, trackerList)
	// A resume that revived more than the newest publication says so: each of
	// these sequences answers the pinned links that name it.
	if len(result.Seeded) > 1 {
		fmt.Printf("publications %v\n", result.Seeded)
	}
	if result.TorrentPath != "" {
		fmt.Printf("torrent %s\n", result.TorrentPath)
	}
	if !limits.Unlimited() {
		fmt.Printf("limits %s\n", limits)
	}
	stopDiscovery, err := startDiscovery(ctx, result, flags.repo, &flags.dht)
	if err != nil {
		return err
	}
	defer stopDiscovery()
	fmt.Println("serving; press ctrl-c to stop")
	fmt.Println("to let someone else clone this repository, send them the line above starting with \"share\"")
	watchUploads(ctx, []uploads{result.Seeder})
	<-ctx.Done()
	return nil
}

func runResolve(args []string) error {
	fs := newFlagSet("resolve")
	var loc locators
	loc.register(fs)
	timeout := fs.Duration("timeout", 0, "bound on a magnet resolution (default 2m)")
	var flags dhtFlags
	flags.register(fs, false)
	var trackers trackerFlags
	trackers.register(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := trackers.applyEnv(); err != nil {
		return fmt.Errorf("apply tracker flags: %w", err)
	}
	if *timeout == 0 {
		*timeout = fetch.TimeoutFromEnv(0)
	}
	// With a pointer or magnet, --id is an identity pin rather than a second
	// locator. On its own it remains the repository-name DHT locator.
	wantRepository := loc.repoID
	if loc.repoID != "" && (loc.pointer != "" || loc.magnet != "") {
		loc.repoID = ""
	}
	source, err := resolverFor(loc, &flags, *timeout)
	if err != nil {
		return err
	}
	defer fetch.CloseSource(source)
	resolved, err := fetch.Resolve(context.Background(), source, wantRepository)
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
	var loc locators
	loc.register(fs)
	var flags dhtFlags
	flags.register(fs, false)
	var trackers trackerFlags
	trackers.register(fs)
	var daemonPolicy daemonFlags
	daemonPolicy.register(fs)
	if err := fs.Parse(flagsBeforeArgs(fs, args)); err != nil {
		return err
	}
	if err := trackers.applyEnv(); err != nil {
		return fmt.Errorf("apply tracker flags: %w", err)
	}
	location, target, err := cloneLocation(loc, fs.Args())
	if err != nil {
		return err
	}
	// The daemon policy validates before any transfer starts: the bypass and
	// a remote endpoint cannot be combined, and a bad policy is a usage
	// error rather than a silent direct fallback.
	daemonSettings, err := daemonPolicy.settings()
	if err != nil {
		return err
	}
	cacheRoot, err := fetch.DefaultCacheRoot()
	if err != nil {
		return err
	}
	logx.Infof("clone requested; destination=%s", target)
	logx.Debugf("clone cache=%s", cacheRoot)
	if _, err := exec.LookPath("git"); err != nil {
		// No canonical git: fetch the verified mirror and build the working copy
		// from it with the local backend, so cloning a snapshot is a base feature.
		return cloneWithoutGit(location, target, cacheRoot, &flags, daemonSettings)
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
		logx.Environment(),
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
	// git-remote-got is a child process, so its daemon policy travels in its
	// environment too (plan/daemon.md §8): an explicit flag replaces the
	// variable the shell exported, exactly as it did for the flags above.
	cmd.Env = applyDaemonFlagsToEnv(cmd.Env, &daemonPolicy)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git clone got::%s: %w", location, err)
	}
	// The helper fetched into the shared cache: the daemon takes over the
	// persistent seeding when the helper's process goes away.
	registerWithDaemon(daemonSettings, cacheRoot, "clone")
	return recordFollowOrigin(target, location)
}

// recordFollowOrigin points the clone's origin at the locator it came from, marked to
// follow the newest publication when that locator pins one.
//
// The clone itself used the pin, so the checkout is exactly the publication that was
// shared; only later fetches follow. That is what "clone this line, then pull
// updates" means, and it is why the marker is recorded rather than applied: a pinned
// clone must stay reproducible.
func recordFollowOrigin(target, location string) error {
	origin := followOrigin(location)
	if origin == location {
		return nil
	}
	cmd := exec.Command("git", "-C", target, "remote", "set-url", "origin", source.Prefix+origin)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("record origin %s: %w", source.Prefix+origin, err)
	}
	fmt.Printf("remote origin %s%s\n", source.Prefix, origin)
	return nil
}

// followOrigin marks a locator that pins one publication so later fetches follow the
// newest one. A locator that already names the repository and no publication — a bare
// repository ID — is left alone, and so is a locator that names no repository at all
// (a pointer file), because there is nothing to follow by name.
func followOrigin(location string) string {
	target := strings.TrimPrefix(location, source.Prefix)
	if strings.HasPrefix(target, source.FollowPrefix) || source.IsRepoID(target) {
		return location
	}
	if source.RepositoryOf(target) == "" {
		return location
	}
	return source.FollowPrefix + location
}

// helperBinaryNames lists the helper's file name per platform build, so the
// beside-the-executable lookup works on Windows where Go appends .exe.
func helperBinaryNames() []string {
	if runtime.GOOS == "windows" {
		return []string{"git-remote-got.exe", "git-remote-got"}
	}
	return []string{"git-remote-got"}
}

// helperDirBeside returns the directory holding the helper next to this
// executable, or "" when it is not there.
func helperDirBeside() string {
	self, err := os.Executable()
	if err != nil {
		return ""
	}
	dir := filepath.Dir(self)
	for _, name := range helperBinaryNames() {
		if _, statErr := os.Stat(filepath.Join(dir, name)); statErr == nil {
			return dir
		}
	}
	return ""
}

// helperInstallDir finds the directory holding git-remote-got so a clone works
// without a global install. The binary sitting next to this `got` wins: got and
// its helper are one protocol implementation, and picking a stale copy from PATH
// would silently mix two versions of it.
func helperInstallDir() (string, error) {
	if dir := helperDirBeside(); dir != "" {
		return dir, nil
	}
	if path, lookErr := exec.LookPath("git-remote-got"); lookErr == nil {
		return filepath.Dir(path), nil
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
		if arg == "--" {
			// Keep a separator in the reordered argv too. Otherwise a literal
			// -vvv would be parsed again after moving ahead of positionals.
			positional = append(positional, args[i+1:]...)
			return append(append(flags, "--"), positional...)
		}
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
