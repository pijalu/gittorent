GO ?= go
BIN := bin

.PHONY: all build install test check vet lint e2e clean

all: check

build:
	@mkdir -p $(BIN)
	$(GO) build -o $(BIN)/got ./cmd/got
	$(GO) build -o $(BIN)/git-remote-got ./cmd/git-remote-got

# install both CLIs into GOBIN ($(go env GOBIN), else $(go env GOPATH)/bin).
install:
	$(GO) install ./cmd/got ./cmd/git-remote-got

test:
	$(GO) test ./... -count=1

vet:
	$(GO) vet ./...

lint:
	staticcheck ./...
	gocognit -over 20 $(wildcard internal cmd)
	gocyclo -over 15 $(wildcard internal cmd)

check: vet lint test

# end-to-end tests drive real git + loopback torrents; they are tagged e2e.
e2e:
	$(GO) test -tags e2e ./... -count=1 -run 'E2E' -v

clean:
	rm -rf $(BIN)
