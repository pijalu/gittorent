// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package fetch

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// EnvFetchTimeout names the environment variable that bounds one fetch run
// where no flag reaches: `git-remote-got` is spawned by Git with no way to
// pass flags, so operators raise the bound for large or slow publications
// through the environment instead. Git exports its environment to remote
// helpers, so the variable reaches the helper child process unchanged.
const EnvFetchTimeout = "GOT_FETCH_TIMEOUT"

// MinFetchTimeout is the shortest run the environment may ask for: below it a
// fetch cannot even announce itself before being cancelled.
const MinFetchTimeout = time.Second

// TimeoutFromEnv returns the fetch timeout the environment asks for, or
// fallback when the variable is unset or unusable. Values are Go duration
// strings ("90s", "10m", "1h30m"); an integer is accepted as seconds. An
// invalid or too-short value is reported on stderr and ignored, because a
// typo must not silently shorten a download.
func TimeoutFromEnv(fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(EnvFetchTimeout))
	if raw == "" {
		return fallback
	}
	d, err := parseDuration(raw)
	if err != nil {
		fmt.Fprintf(os.Stderr, "git-remote-got: ignoring %s=%q: %v\n", EnvFetchTimeout, raw, err)
		return fallback
	}
	if d < MinFetchTimeout {
		fmt.Fprintf(os.Stderr, "git-remote-got: ignoring %s=%q: below the %s minimum\n",
			EnvFetchTimeout, raw, MinFetchTimeout)
		return fallback
	}
	return d
}

// parseDuration accepts Go duration strings and bare integers as seconds.
func parseDuration(raw string) (time.Duration, error) {
	if secs, err := strconv.Atoi(raw); err == nil {
		return time.Duration(secs) * time.Second, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("want a duration like 90s or 10m: %w", err)
	}
	return d, nil
}
