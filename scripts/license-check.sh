#!/bin/sh
# Copyright (C) 2026 Pierre Poissinger
# SPDX-License-Identifier: GPL-3.0-or-later
#
# Self-check for the project's own licensing:
#   1. LICENSE is the verbatim GNU GPL v3 text distributed by gnu.org.
#   2. Every tracked, non-research Go file carries the SPDX header.
#
# Dependency licenses are audited by hand in docs/licensing.md; this script is
# offline and cannot verify them.

set -eu

SPDX_ID='GPL-3.0-or-later'
SPDX_LINE='// SPDX-License-Identifier: GPL-3.0-or-later'
GPL_BYTES=35149
GPL_LINES=674
GPL_SHA256='3972dc9744f6499f0f9b2dbf76696f2ae7ad8af9b23dde66d6af86c9dfb36986'
GPL_FIRST='                    GNU GENERAL PUBLIC LICENSE'
GPL_LAST='<https://www.gnu.org/licenses/why-not-lgpl.html>.'

status=0

note() { printf 'license: %s\n' "$*" >&2; }
fail() { note "$*"; status=1; }

sha256_file() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | cut -d' ' -f1
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | cut -d' ' -f1
	else
		return 1
	fi
}

check_license_text() {
	if [ ! -f LICENSE ]; then
		fail 'LICENSE is missing'
		return
	fi
	if digest=$(sha256_file LICENSE); then
		if [ "$digest" != "$GPL_SHA256" ]; then
			fail "LICENSE sha256 is $digest, want $GPL_SHA256 (verbatim https://www.gnu.org/licenses/gpl-3.0.txt)"
		fi
	else
		fail 'neither sha256sum nor shasum is available; cannot verify LICENSE'
	fi
	bytes=$(wc -c <LICENSE | tr -d ' ')
	if [ "$bytes" != "$GPL_BYTES" ]; then
		fail "LICENSE is $bytes bytes, want $GPL_BYTES"
	fi
	lines=$(wc -l <LICENSE | tr -d ' ')
	if [ "$lines" != "$GPL_LINES" ]; then
		fail "LICENSE has $lines lines, want $GPL_LINES"
	fi
	first=$(head -1 LICENSE)
	if [ "$first" != "$GPL_FIRST" ]; then
		fail "LICENSE first line is '$first', want the GNU GPLv3 banner"
	fi
	last=$(tail -1 LICENSE)
	if [ "$last" != "$GPL_LAST" ]; then
		fail "LICENSE last line is '$last', want the GNU LGPL pointer line"
	fi
}

check_spdx_headers() {
	checked=0
	for file in $(git ls-files '*.go' | grep -v '^research/'); do
		checked=$((checked + 1))
		if ! head -5 "$file" | grep -qxF "$SPDX_LINE"; then
			fail "$file: missing '$SPDX_LINE' in the first five lines"
		fi
	done
	if [ "$checked" -eq 0 ]; then
		fail 'no Go files found; run from the repository root with a populated index'
	fi
	printf 'license: %s, LICENSE ok, %s Go files carry the SPDX header\n' "$SPDX_ID" "$checked"
}

check_license_text
check_spdx_headers

exit "$status"
