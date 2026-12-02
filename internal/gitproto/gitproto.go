// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package gitproto encodes and decodes Git's pkt-line framing: the four
// hexadecimal length prefix, the flush-pkt marker, and the side-band channel
// wrapper used by receive-pack. The daemon's receive-pack service and its
// tests share this package, so the wire bytes match what canonical Git
// speaks (plan/daemon.md §12.2).
package gitproto

import (
	"bytes"
	"errors"
	"fmt"
)

// FlushPkt is the zero-length pkt-line that ends a section.
const FlushPkt = "0000"

// maxPktPayload bounds one pkt-line payload: 65516 bytes plus the length
// prefix is the largest frame Git accepts.
const maxPktPayload = 65516

// ErrTruncated reports a pkt-line that ends mid-frame.
var ErrTruncated = errors.New("truncated pkt-line")

// Encode frames one payload line. A trailing newline is added when the line
// does not already end with one, matching what send-pack and receive-pack
// write for command and status lines.
func Encode(line string) string {
	if line != "" && line[len(line)-1] != '\n' {
		line += "\n"
	}
	n := len(line) + 4
	return fmt.Sprintf("%04x", n) + line
}

// Flush returns the flush-pkt marker.
func Flush() string { return FlushPkt }

// SideBand wraps one payload chunk in a side-band channel frame: the band
// number followed by the raw bytes, inside one pkt-line. Payload must fit
// within one frame; callers chunk data at 64 KiB boundaries.
func SideBand(band byte, payload []byte) []byte {
	body := append([]byte{band}, payload...)
	n := len(body) + 4
	return append([]byte(fmt.Sprintf("%04x", n)), body...)
}

// SideBandMaxPayload is the largest payload one side-band-64k frame carries.
const SideBandMaxPayload = 65515 - 1

// decoder turns a byte stream into pkt-lines incrementally.
type Decoder struct {
	buf []byte
}

// NewDecoder starts a decoder over already-buffered bytes.
func NewDecoder(data []byte) *Decoder { return &Decoder{buf: data} }

// Next returns the next complete pkt-line payload. isFlush reports the
// section-ending flush-pkt (whose payload is empty). ok is false when more
// bytes are needed. The decoder consumes exactly the bytes of the line it
// returns.
func (d *Decoder) Next() (payload string, isFlush, ok bool) {
	if len(d.buf) < 4 {
		return "", false, false
	}
	n := 0
	for i := 0; i < 4; i++ {
		c := d.buf[i]
		switch {
		case c >= '0' && c <= '9':
			n = n*16 + int(c-'0')
		case c >= 'a' && c <= 'f':
			n = n*16 + int(c-'a') + 10
		default:
			// Not hex: the stream is corrupt, not merely incomplete.
			n = -1
		}
	}
	if n == 0 {
		d.buf = d.buf[4:]
		return "", true, true
	}
	if n < 0 || n < 4 || n > maxPktPayload+4 {
		// The caller treats a bad length as fatal for the session.
		d.buf = nil
		return "", false, true
	}
	if len(d.buf) < n {
		return "", false, false
	}
	payload = string(d.buf[4:n])
	d.buf = d.buf[n:]
	return payload, false, true
}

// Feed appends bytes read from the stream.
func (d *Decoder) Feed(data []byte) { d.buf = append(d.buf, data...) }

// Pending reports buffered bytes awaiting a complete frame.
func (d *Decoder) Pending() int { return len(d.buf) }

// Rest returns every buffered byte: the pack data that did not arrive as
// pkt-lines.
func (d *Decoder) Rest() []byte { return d.buf }

// Reset drops everything buffered.
func (d *Decoder) Reset() { d.buf = nil }

// FirstLine returns one pkt-line's payload without its trailing newline.
func FirstLine(payload string) string {
	if i := bytes.IndexByte([]byte(payload), '\n'); i >= 0 {
		return payload[:i]
	}
	return payload
}
