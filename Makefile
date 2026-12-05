GO ?= go
BIN := bin

# --- pinned dev toolchain -------------------------------------------------
# `make tools` installs the exact lint binaries the CI gate uses, so a local
# `make check` and a workflow run cannot disagree about what "clean" means.
# The workflows install nothing themselves: they call `make tools`, which keeps
# a single source of truth for the pins.
#
# staticcheck's source of truth is https://github.com/dominikh/go-tools. That
# repository declares the module `honnef.co/go/tools`, so its tag v0.8.2 is
# honnef.co/go/tools@v0.8.2 on the module proxy: installing by module path and
# tag is the same code as cloning the repo at the tag and building
# ./cmd/staticcheck, minus the checkout. Tags only — never @latest.
STATICCHECK_MOD := honnef.co/go/tools
GOCCOGNIT_MOD := github.com/uudashr/gocognit
GOCYCLO_MOD := github.com/fzipp/gocyclo

STATICCHECK_VERSION ?= v0.8.2
GOCCOGNIT_VERSION ?= v1.3.0
GOCYCLO_VERSION ?= v0.6.0

# --- protobuf pipeline -----------------------------------------------------
# The control protocol (proto/gotd/v1/daemon.proto) is compiled and generated
# with pinned Go tools only: buf (compiler + lint), protoc-gen-go, and
# protoc-gen-go-grpc. protoc-gen-go's version always matches the
# google.golang.org/protobuf runtime in go.mod so the generated code and the
# linked runtime agree. `make proto` regenerates internal/gotd/v1 from the
# committed .proto; generated files are checked in.
BUF_MOD := github.com/bufbuild/buf
PROTOC_GEN_GO_MOD := google.golang.org/protobuf/cmd/protoc-gen-go
PROTOC_GEN_GO_GRPC_MOD := google.golang.org/grpc/cmd/protoc-gen-go-grpc

BUF_VERSION ?= v1.75.0
PROTOC_GEN_GO_VERSION ?= v1.36.12
PROTOC_GEN_GO_GRPC_VERSION ?= v1.6.2

# Install into GOBIN, falling back to GOPATH/bin exactly like the go command,
# and invoke the tools by absolute path: a stray copy earlier on PATH must not
# be able to satisfy the gate.
GOBIN ?= $(shell $(GO) env GOBIN)
ifeq ($(strip $(GOBIN)),)
GOBIN := $(shell $(GO) env GOPATH)/bin
endif

STATICCHECK := $(GOBIN)/staticcheck
GOCCOGNIT := $(GOBIN)/gocognit
GOCYCLO := $(GOBIN)/gocyclo

BUF := $(GOBIN)/buf
PROTOC_GEN_GO := $(GOBIN)/protoc-gen-go
PROTOC_GEN_GO_GRPC := $(GOBIN)/protoc-gen-go-grpc

# VERSION stamps the binaries so `got version` reports what was built. A tagged
# build reports the tag; a working copy reports the nearest tag plus a dirty
# marker. Binaries installed with `go install module@version` do not need this:
# they fall back to the module version embedded by the go command.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo devel)
LDFLAGS := -X github.com/pijalu/got/internal/version.stamped=$(VERSION)

.PHONY: all build cross install tools test check vet lint license loc proto site terminals terminals-check record-terminals record-terminals-check e2e clean

all: check

build:
	@mkdir -p $(BIN)
	$(GO) build -ldflags "$(LDFLAGS)" -o $(BIN)/got ./cmd/got
	$(GO) build -ldflags "$(LDFLAGS)" -o $(BIN)/git-remote-got ./cmd/git-remote-got

# cross proves every supported target still compiles, on any host. CGO is off
# because the release archives are static Go plus an exec'd git, and a cgo
# dependency would silently narrow the matrix. Windows additionally type-checks
# its own test files, which cannot run on a unix host: the platform-specific
# lock and permission code is compiled there even though nothing executes it.
CROSS_TARGETS := darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64 windows/arm64

cross:
	@set -e; for target in $(CROSS_TARGETS); do \
		os=$${target%/*}; arch=$${target#*/}; \
		echo "cross: $$os/$$arch"; \
		GOOS=$$os GOARCH=$$arch CGO_ENABLED=0 $(GO) build ./cmd/got ./cmd/git-remote-got; \
	done
	GOOS=windows CGO_ENABLED=0 $(GO) vet ./...

# install both CLIs into GOBIN ($(go env GOBIN), else $(go env GOPATH)/bin).
install:
	$(GO) install -ldflags "$(LDFLAGS)" ./cmd/got ./cmd/git-remote-got

test:
	$(GO) test ./... -count=1

# site renders every canonical project document and validates all local links
# before producing the artifact used by local previews and GitHub Pages.
site:
	$(GO) run ./cmd/gotdocs -source . -output dist/site

terminals:
	$(GO) run ./cmd/gotdocs terminals -source .

terminals-check:
	$(GO) run ./cmd/gotdocs terminals -source . -check

# Re-execute the real loopback workflows and regenerate every named terminal block.
record-terminals: build
	@work=$$(mktemp -d); trap 'rm -rf "$$work"' EXIT INT TERM; \
	$(GO) run ./cmd/gotdocs record -work "$$work" -bin $(BIN) -output docs/terminal-recording.json
	$(MAKE) terminals

record-terminals-check: build
	@work=$$(mktemp -d); trap 'rm -rf "$$work"' EXIT INT TERM; \
	$(GO) run ./cmd/gotdocs record -check -work "$$work" -bin $(BIN) -output docs/terminal-recording.json

# tools installs any pinned binary that is missing from GOBIN or was built
# from a different version, then proves every installed binary really is the
# pinned one (go install honours no lock file for module@version installs, so
# the check is not redundant). Skipping already-current binaries keeps a
# cached GOBIN — CI caches the directory keyed on this Makefile — a fast
# no-op instead of six module downloads and compiles per run.
#
# Each spec is BIN MODULE CMD VERSION: BIN is where the binary lives, MODULE
# the module path `go version -m` must report, CMD the package `go install`
# builds when the binary needs (re)installing, VERSION the pin.
tools:
	@set -e; for spec in \
		"$(STATICCHECK) $(STATICCHECK_MOD) $(STATICCHECK_MOD)/cmd/staticcheck $(STATICCHECK_VERSION)" \
		"$(GOCCOGNIT) $(GOCCOGNIT_MOD) $(GOCCOGNIT_MOD)/cmd/gocognit $(GOCCOGNIT_VERSION)" \
		"$(GOCYCLO) $(GOCYCLO_MOD) $(GOCYCLO_MOD)/cmd/gocyclo $(GOCYCLO_VERSION)" \
		"$(BUF) $(BUF_MOD) $(BUF_MOD)/cmd/buf $(BUF_VERSION)" \
		"$(PROTOC_GEN_GO) google.golang.org/protobuf $(PROTOC_GEN_GO_MOD) $(PROTOC_GEN_GO_VERSION)" \
		"$(PROTOC_GEN_GO_GRPC) $(PROTOC_GEN_GO_GRPC_MOD) $(PROTOC_GEN_GO_GRPC_MOD) $(PROTOC_GEN_GO_GRPC_VERSION)"; do \
		set -- $$spec; bin=$$1 mod=$$2 cmd=$$3 ver=$$4; \
		if [ -x "$$bin" ] && $(GO) version -m "$$bin" 2>/dev/null | awk -v mod="$$mod" -v ver="$$ver" \
			'$$1=="mod" && $$2==mod && $$3==ver {found=1} END {exit !found}'; then \
			echo "tool $$bin already at $$mod $$ver"; \
			continue; \
		fi; \
		echo "installing $$cmd@$$ver"; \
		GOBIN=$(GOBIN) $(GO) install "$$cmd@$$ver"; \
	done
	@set -e; for spec in \
		"$(STATICCHECK) $(STATICCHECK_MOD) $(STATICCHECK_VERSION)" \
		"$(GOCCOGNIT) $(GOCCOGNIT_MOD) $(GOCCOGNIT_VERSION)" \
		"$(GOCYCLO) $(GOCYCLO_MOD) $(GOCYCLO_VERSION)"; do \
		set -- $$spec; \
		$(GO) version -m "$$1" | awk -v bin="$$1" -v mod="$$2" -v ver="$$3" \
			'$$1=="mod" && $$2==mod && $$3==ver {found=1} END {if (!found) {print "tool mismatch: " bin " (want " mod " " ver ")"; exit 1}}'; \
	done
	@set -e; for spec in \
		"$(BUF) $(BUF_MOD) $(BUF_VERSION)" \
		"$(PROTOC_GEN_GO) google.golang.org/protobuf $(PROTOC_GEN_GO_VERSION)" \
		"$(PROTOC_GEN_GO_GRPC) $(PROTOC_GEN_GO_GRPC_MOD) $(PROTOC_GEN_GO_GRPC_VERSION)"; do \
		set -- $$spec; \
		$(GO) version -m "$$1" | awk -v bin="$$1" -v mod="$$2" -v ver="$$3" \
			'$$1=="mod" && $$2==mod && $$3==ver {found=1} END {if (!found) {print "tool mismatch: " bin " (want " mod " " ver ")"; exit 1}}'; \
	done

vet:
	$(GO) vet ./...
	# e2e files are behind a build tag, so the plain pass never sees them.
	$(GO) vet -tags e2e ./...

lint: loc
	@for tool in $(STATICCHECK) $(GOCCOGNIT) $(GOCYCLO); do \
		test -x "$$tool" || { echo "$$tool missing or not executable — run 'make tools'"; exit 1; }; \
	done
	$(STATICCHECK) ./...
	$(STATICCHECK) -tags e2e ./...
	$(GOCCOGNIT) -over 15 $(wildcard internal cmd)
	$(GOCYCLO) -over 12 $(wildcard internal cmd)

# loc enforces the file-size budget: 500 lines is the target, 1000 the hard cap.
# research/ is provenance and is exempt.
loc:
	@status=0; for f in $$(git ls-files '*.go' | grep -v '^research/' | grep -v '\.pb\.go$$'); do \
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

check: vet lint license test cross terminals-check site

# proto lints and regenerates the control protocol from proto/gotd/v1. It
# uses the pinned tools from `make tools` and prepends the SPDX header to the
# generated files so the license gate accepts them. Generated code is checked
# in; a regeneration that changes checked-in files must be part of the change
# that modifies daemon.proto.
proto:
	PATH="$(GOBIN):$(PATH)" $(BUF) lint --path proto/gotd/v1 .
	PATH="$(GOBIN):$(PATH)" $(BUF) generate
	sh scripts/add-generated-headers.sh internal/gotd/v1/*.pb.go
	$(GO) fmt ./internal/gotd/...

# end-to-end tests drive real git + loopback torrents; they are tagged e2e.
e2e: record-terminals-check
	# The full loopback suite takes ~13 minutes on a fast laptop and CI runners
	# are slower; go's default 10m test timeout cuts it off mid-suite.
	$(GO) test -tags e2e ./... -count=1 -run 'E2E' -v -timeout 25m

# e2e-network proves the tool on a real network rather than loopback: it publishes this
# repository, then clones it from a Linux container that dials the host's LAN address,
# with a separate cache. Needs docker; takes about half a minute.
e2e-network:
	@sh scripts/e2e-network.sh

# e2e-nat proves the tool across a real NAT rather than a directly-connected LAN: a
# publisher behind a masquerading router that forwards one port and does not hairpin, a
# consumer on the far side that clones through that forward — then the same again with a
# test-only UPnP gateway that installs the mapping, so the consumer needs only the share
# string. Needs docker (privileged, for network namespaces); about twenty seconds.
e2e-nat:
	@sh scripts/e2e-nat.sh

# e2e-interop hands a got publication to a client this project does not own: aria2c, a
# mainstream C++ BitTorrent client, downloads the seeder's chunk packs through a minimal
# tracker, and every file is compared byte for byte. Needs docker; about half a minute.
e2e-interop:
	@sh scripts/e2e-interop.sh

clean:
	rm -rf $(BIN)
