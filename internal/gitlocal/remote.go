// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"fmt"
	"sort"

	"github.com/go-git/go-git/v6/config"
)

// Remote is one configured remote with its URLs and fetch refspecs.
type Remote struct {
	Name string
	URLs []string
	// Fetch is the fetch refspec list, e.g. +refs/heads/*:refs/remotes/origin/*.
	Fetch []string
}

// Remotes lists the configured remotes, sorted by name.
func (r *Repo) Remotes() ([]Remote, error) {
	remotes, err := r.repo.Remotes()
	if err != nil {
		return nil, fmt.Errorf("remotes of %s: %w", r.path, err)
	}
	out := make([]Remote, 0, len(remotes))
	for _, remote := range remotes {
		cfg := remote.Config()
		fetch := make([]string, 0, len(cfg.Fetch))
		for _, refspec := range cfg.Fetch {
			fetch = append(fetch, refspec.String())
		}
		out = append(out, Remote{Name: cfg.Name, URLs: cfg.URLs, Fetch: fetch})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// AddRemote configures a remote with the same fetch refspec `git remote add`
// writes, so a repository go-git configured fetches like any other.
func (r *Repo) AddRemote(name, url string) error {
	cfg := &config.RemoteConfig{
		Name:  name,
		URLs:  []string{url},
		Fetch: []config.RefSpec{config.RefSpec(fmt.Sprintf("+refs/heads/*:refs/remotes/%s/*", name))},
	}
	if _, err := r.repo.CreateRemote(cfg); err != nil {
		return fmt.Errorf("add remote %q to %s: %w", name, r.path, err)
	}
	return nil
}

// RemoveRemote deletes a configured remote.
func (r *Repo) RemoveRemote(name string) error {
	if err := r.repo.DeleteRemote(name); err != nil {
		return fmt.Errorf("remove remote %q from %s: %w", name, r.path, err)
	}
	return nil
}
