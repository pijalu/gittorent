package gitx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sort"
	"strings"

	"got.local/got/internal/refs"
)

// InitMirror creates an empty bare mirror suitable for applying bundles.
func (r *Runner) InitMirror(ctx context.Context, dir string) error {
	if err := r.Run(ctx, "", "init", "-q", "--bare", dir); err != nil {
		return fmt.Errorf("init bare mirror: %w", err)
	}
	for _, kv := range [][2]string{
		{"core.logAllRefUpdates", "false"},
		{"gc.auto", "0"},
	} {
		if err := r.Run(ctx, dir, "config", kv[0], kv[1]); err != nil {
			return fmt.Errorf("configure mirror (%s): %w", kv[0], err)
		}
	}
	return nil
}

// IsEmptyRepo reports whether dir is a repository without a HEAD commit yet.
func (r *Runner) IsEmptyRepo(ctx context.Context, dir string) bool {
	err := r.Run(ctx, dir, "rev-parse", "--verify", "HEAD")
	return err != nil
}

// CreateBundle writes a bundle of revs to out, excluding prerequisites.
// It returns ErrEmptyBundle when Git refuses to produce an empty bundle.
func (r *Repo) CreateBundle(ctx context.Context, out string, revs, prerequisites []string) error {
	if len(revs) == 0 {
		return fmt.Errorf("create bundle: %w", ErrEmptyBundle)
	}
	args := append([]string{"-C", r.GitDir, "bundle", "create", out}, revs...)
	if len(prerequisites) > 0 {
		args = append(args, "--not")
		args = append(args, prerequisites...)
	}
	if _, err := r.Runner.Output(ctx, "", args...); err != nil {
		if isEmptyBundleError(err) {
			return fmt.Errorf("%w: %v", ErrEmptyBundle, err)
		}
		return fmt.Errorf("create bundle: %w", err)
	}
	return nil
}

func isEmptyBundleError(err error) bool {
	var cmdErr *CommandError
	if !errors.As(err, &cmdErr) {
		return false
	}
	return strings.Contains(strings.ToLower(cmdErr.Stderr), "empty bundle")
}

// VerifyBundle runs `git bundle verify` in repoDir, which must hold any
// prerequisites the bundle declares.
func (r *Runner) VerifyBundle(ctx context.Context, repoDir, bundlePath string) error {
	if err := r.Run(ctx, repoDir, "bundle", "verify", "--quiet", bundlePath); err != nil {
		return fmt.Errorf("verify bundle %s: %w", bundlePath, err)
	}
	return nil
}

// Unbundle imports a bundle's objects into the mirror without touching refs.
func (r *Runner) Unbundle(ctx context.Context, mirrorDir, bundlePath string) error {
	if err := r.Run(ctx, mirrorDir, "bundle", "unbundle", bundlePath); err != nil {
		return fmt.Errorf("unbundle %s: %w", bundlePath, err)
	}
	return nil
}

// ValidateRefName asks canonical Git whether name is a valid ref name.
func (r *Runner) ValidateRefName(ctx context.Context, name string) error {
	if !refs.IsPublic(name) {
		return fmt.Errorf("ref %q is outside the published namespaces", name)
	}
	if err := r.Run(ctx, "", "check-ref-format", name); err != nil {
		return fmt.Errorf("invalid ref name %q: %w", name, err)
	}
	return nil
}

// CurrentRefs lists published refs in repoDir.
func (r *Runner) CurrentRefs(ctx context.Context, repoDir string) (map[string]string, error) {
	out, err := r.Output(ctx, repoDir, "for-each-ref", "--format=%(refname)%00%(objectname)", "refs/heads", "refs/tags")
	if err != nil {
		return nil, fmt.Errorf("list refs in %s: %w", repoDir, err)
	}
	current := make(map[string]string)
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		name, oid, ok := strings.Cut(line, "\x00")
		if !ok || !refs.IsPublic(name) {
			continue
		}
		current[name] = oid
	}
	return current, nil
}

// ReconcileRefs makes the mirror's published refs exactly match want and points
// HEAD at headRef. Every incoming name is validated by canonical Git first.
func (r *Runner) ReconcileRefs(ctx context.Context, mirrorDir, headRef string, want map[string]string) error {
	if len(want) == 0 {
		return fmt.Errorf("reconcile refs: empty ref set")
	}
	if err := r.ValidateRefName(ctx, headRef); err != nil {
		return err
	}
	current, err := r.CurrentRefs(ctx, mirrorDir)
	if err != nil {
		return err
	}
	var script strings.Builder
	for _, name := range sortedKeys(want) {
		oid := want[name]
		if !refs.ValidOID(oid) {
			return fmt.Errorf("reconcile refs: ref %q has invalid object id %q", name, oid)
		}
		if err := r.ValidateRefName(ctx, name); err != nil {
			return err
		}
		fmt.Fprintf(&script, "update %s %s\n", name, oid)
	}
	for _, name := range sortedKeys(current) {
		if _, keep := want[name]; keep {
			continue
		}
		fmt.Fprintf(&script, "delete %s\n", name)
	}
	if err := r.updateRefs(ctx, mirrorDir, script.String()); err != nil {
		return err
	}
	if err := r.Run(ctx, mirrorDir, "symbolic-ref", "HEAD", headRef); err != nil {
		return fmt.Errorf("set mirror HEAD to %s: %w", headRef, err)
	}
	return nil
}

func (r *Runner) updateRefs(ctx context.Context, repoDir, script string) error {
	cmd := exec.CommandContext(ctx, r.Git, "update-ref", "--stdin")
	cmd.Dir = repoDir
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("update refs in %s: %v: %s", repoDir, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Fsck verifies object and ref integrity of a repository.
func (r *Runner) Fsck(ctx context.Context, repoDir string) error {
	if err := r.Run(ctx, repoDir, "fsck", "--strict", "--no-dangling", "--no-progress"); err != nil {
		return fmt.Errorf("fsck %s: %w", repoDir, err)
	}
	return nil
}

// HasObject reports whether repoDir contains the object oid.
func (r *Runner) HasObject(ctx context.Context, repoDir, oid string) (bool, error) {
	if !refs.ValidOID(oid) {
		return false, fmt.Errorf("invalid object id %q", oid)
	}
	err := r.Run(ctx, repoDir, "cat-file", "-e", oid)
	if err == nil {
		return true, nil
	}
	var cmdErr *CommandError
	if errors.As(err, &cmdErr) {
		return false, nil
	}
	return false, err
}

// UploadPack serves the mirror to a Git client over the given streams.
func (r *Runner) UploadPack(ctx context.Context, mirrorDir string, stdin io.Reader, stdout, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, r.Git, "upload-pack", mirrorDir)
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
