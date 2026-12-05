// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"fmt"
	"os"
	"path/filepath"

	gitconfig "github.com/go-git/go-git/v6/config"
)

// identityOverride resolves the same author-identity scopes as canonical Git,
// from highest to lowest precedence. Name and email are resolved independently:
// an environment-only name does not hide a configured email, for example.
func (r *Repo) identityOverride(author *Signature) (string, string, error) {
	identity := environmentIdentity(author)
	if identity.complete() {
		return identity.Name, identity.Email, nil
	}
	cfg, err := r.repo.Config()
	if err != nil {
		return "", "", fmt.Errorf("read repository identity in %s: %w", r.path, err)
	}
	identity = identity.withFallback(Signature{Name: cfg.User.Name, Email: cfg.User.Email})
	if identity.complete() {
		return identity.Name, identity.Email, nil
	}
	global, err := globalIdentity()
	if err != nil {
		return "", "", err
	}
	identity = identity.withFallback(global)
	return identity.Name, identity.Email, nil
}

func environmentIdentity(author *Signature) Signature {
	environment := Signature{Name: os.Getenv("GIT_AUTHOR_NAME"), Email: os.Getenv("GIT_AUTHOR_EMAIL")}
	if author == nil {
		return environment
	}
	return author.withFallback(environment)
}

func (s Signature) withFallback(fallback Signature) Signature {
	if s.Name == "" {
		s.Name = fallback.Name
	}
	if s.Email == "" {
		s.Email = fallback.Email
	}
	return s
}

func (s Signature) complete() bool { return s.Name != "" && s.Email != "" }

// globalIdentity reads Git's two global config locations in their documented
// order: XDG first, then ~/.gitconfig, whose values win per key. Setting
// GIT_CONFIG_GLOBAL replaces both; Git treats an empty value and /dev/null as
// disabling global config.
func globalIdentity() (Signature, error) {
	if path, set := os.LookupEnv("GIT_CONFIG_GLOBAL"); set {
		if path == "" || path == os.DevNull {
			return Signature{}, nil
		}
		return readIdentityConfig(path)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Signature{}, fmt.Errorf("locate home directory for Git identity: %w", err)
	}
	xdg := os.Getenv("XDG_CONFIG_HOME")
	if xdg == "" {
		xdg = filepath.Join(home, ".config")
	}
	var identity Signature
	for _, path := range []string{filepath.Join(xdg, "git", "config"), filepath.Join(home, ".gitconfig")} {
		cfg, err := readIdentityConfig(path)
		if err != nil {
			return Signature{}, err
		}
		if cfg.Name != "" {
			identity.Name = cfg.Name
		}
		if cfg.Email != "" {
			identity.Email = cfg.Email
		}
	}
	return identity, nil
}

func readIdentityConfig(path string) (Signature, error) {
	file, err := os.Open(path)
	if os.IsNotExist(err) {
		return Signature{}, nil
	}
	if err != nil {
		return Signature{}, fmt.Errorf("open Git identity config %s: %w", path, err)
	}
	defer file.Close()
	cfg, err := gitconfig.ReadConfig(file)
	if err != nil {
		return Signature{}, fmt.Errorf("parse Git identity config %s: %w", path, err)
	}
	return Signature{Name: cfg.User.Name, Email: cfg.User.Email}, nil
}
