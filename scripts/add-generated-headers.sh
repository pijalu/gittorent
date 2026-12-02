#!/bin/sh
# Copyright (C) 2026 Pierre Poissinger
# SPDX-License-Identifier: GPL-3.0-or-later
#
# Prepend the project SPDX header to generated protobuf Go files. protoc-gen-go
# does not carry file headers from the .proto into the .pb.go output, and the
# license gate requires the SPDX line in the first five lines of every tracked
# Go file. Idempotent: files that already carry the header are left alone.

set -eu

HEADER='// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later'

for file in "$@"; do
	if head -5 "$file" | grep -qF 'SPDX-License-Identifier'; then
		continue
	fi
	tmp="$file.tmp-header"
	{
		printf '%s\n' "$HEADER"
		cat "$file"
	} >"$tmp"
	mv "$tmp" "$file"
done
