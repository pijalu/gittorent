// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package packed

import (
	"fmt"
	"time"

	"github.com/pijalu/gittorent/internal/magnet"
)

// Source fetches a packed publication by running the magnet path: same peer
// hints, same BEP-9 metadata exchange, same verification. It exists to keep the
// *location* a packed link, so a clone records `got::gotp1:…` as its origin
// instead of the 160 characters' worth of magnet the link expands to.
type Source struct {
	*magnet.Source
	location string
}

// NewSource parses a packed link and prepares the resolver that fetches it.
func NewSource(uri, cacheRoot string, timeout time.Duration) (*Source, error) {
	link, err := Parse(uri)
	if err != nil {
		return nil, err
	}
	if cacheRoot == "" {
		return nil, fmt.Errorf("%w: no cache root configured", ErrBadLink)
	}
	expanded, err := link.Magnet()
	if err != nil {
		return nil, err
	}
	inner, err := magnet.NewSource(expanded, cacheRoot, timeout)
	if err != nil {
		return nil, err
	}
	normalized, err := link.String()
	if err != nil {
		return nil, err
	}
	return &Source{Source: inner, location: normalized}, nil
}

// String renders the packed link, which is what a clone URL carries.
func (s *Source) String() string { return s.location }

// Peers reports the peer hints the link carries, for a caller that has to print
// who it is about to ask.
func (s *Source) Peers() []string { return append([]string(nil), s.Link.Peers...) }
