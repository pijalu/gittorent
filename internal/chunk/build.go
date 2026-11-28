// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package chunk

import (
	"context"
	"fmt"
	"sort"

	"github.com/pijalu/gittorent/internal/gitops"
)

// PlanRepository plans and builds the chunks for one repository's published refs,
// writing the pack bytes into scratchDir.
//
// Revisions are always handed to Git in sorted ref-name order so two publishers of
// the same ref state ask Git the same question in the same order.
func PlanRepository(ctx context.Context, runner gitops.Ops, repo gitops.Repo, publishedRefs map[string]string,
	scratchDir string, opts Options,
) ([]Pack, error) {
	revs := sortedNames(publishedRefs)
	if len(revs) == 0 {
		return nil, fmt.Errorf("plan chunks: no published refs")
	}
	objects, err := runner.ReachableObjects(ctx, repo.GitDir(), revs)
	if err != nil {
		return nil, err
	}
	commits, err := runner.LogIntroduced(ctx, repo.GitDir(), revs)
	if err != nil {
		return nil, err
	}
	sizes, err := runner.ObjectSizes(ctx, repo.GitDir(), objects)
	if err != nil {
		return nil, err
	}
	plan, err := PlanOfObjects(commits, objects, sizes, opts)
	if err != nil {
		return nil, err
	}
	return Build(ctx, runner, repo.GitDir(), scratchDir, plan)
}

// sortedNames returns the ref names in a stable order.
func sortedNames(refs map[string]string) []string {
	names := make([]string, 0, len(refs))
	for name := range refs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
