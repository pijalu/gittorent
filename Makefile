GO ?= go
BIN := bin

# VERSION stamps the binaries so `got version` reports what was built. A tagged
# build reports the tag; a working copy reports the nearest tag plus a dirty
# marker. Binaries installed with `go install module@version` do not need this:
# they fall back to the module version embedded by the go command.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo devel)
LDFLAGS := -X github.com/pijalu/gittorent/internal/version.stamped=$(VERSION)

.PHONY: all build install test check vet lint license loc e2e clean

all: check

build:
	@mkdir -p $(BIN)
	$(GO) build -ldflags "$(LDFLAGS)" -o $(BIN)/got ./cmd/got
	$(GO) build -ldflags "$(LDFLAGS)" -o $(BIN)/git-remote-got ./cmd/git-remote-got

# install both CLIs into GOBIN ($(go env GOBIN), else $(go env GOPATH)/bin).
install:
	$(GO) install -ldflags "$(LDFLAGS)" ./cmd/got ./cmd/git-remote-got

test:
	$(GO) test ./... -count=1

vet:
	$(GO) vet ./...

lint: loc
	staticcheck ./...
	gocognit -over 15 $(wildcard internal cmd)
	gocyclo -over 12 $(wildcard internal cmd)

# loc enforces the file-size budget: 500 lines is the target, 1000 the hard cap.
# research/ is provenance and is exempt.
loc:
	@status=0; for f in $$(git ls-files '*.go' | grep -v '^research/'); do \
		lines=$$(wc -l < "$$f"); \
		if [ "$$lines" -gt 1000 ]; then \
			echo "$$f: $$lines lines exceeds the 1000-line hard cap"; status=1; \
		elif [ "$$lines" -gt 500 ]; then \
			echo "warning: $$f: $$lines lines exceeds the 500-line target"; \
		fi; \
	done; exit $$status

# license verifies the GPLv3 text and the SPDX headers; docs/licensing.md records the
# dependency audit and is reviewed by hand when dependencies change.
license:
	@sh scripts/license-check.sh

check: vet lint license test

# end-to-end tests drive real git + loopback torrents; they are tagged e2e.
e2e:
	$(GO) test -tags e2e ./... -count=1 -run 'E2E' -v

clean:
	rm -rf $(BIN)
