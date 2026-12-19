# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

GO          ?= go
BIN_DIR     ?= bin
VERSION     ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS     := -s -w -X main.version=$(VERSION)
FUZZTIME    ?= 10s
COVER_FILE  ?= coverage.out
GOLANGCI    ?= golangci-lint

.PHONY: all build test test-race cover fuzz e2e e2e-live e2e-live-cluster \
        cluster-up cluster-down cluster-smoke docker-build install lint fmt fmt-check vet \
        license-check workarounds vuln tidy-check clean help

all: lint test-race build

## build: compile bin/slurm-mcp
build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN_DIR)/slurm-mcp ./cmd/slurm-mcp

## docker-build: cross-compile linux/amd64 and linux/arm64 in Docker into dist/docker/
##               (needs only a Docker engine; PLATFORMS="linux/amd64" limits it)
docker-build:
	./scripts/docker-build.sh

## install: build for this machine (in Docker) and install /usr/local/bin/slurm-mcp,
##          using sudo for the copy only (PREFIX=~/.local needs no root)
install:
	./scripts/install.sh

## test: unit tests
test:
	$(GO) test ./...

## test-race: unit tests with the race detector
test-race:
	$(GO) test -race ./...

## cover: unit tests with coverage of internal/ (writes $(COVER_FILE))
cover:
	$(GO) test -race -covermode=atomic -coverpkg=./internal/... -coverprofile=$(COVER_FILE) ./...
	$(GO) tool cover -func=$(COVER_FILE) | tail -n 1

## fuzz: run every fuzz target briefly (FUZZTIME=10s)
fuzz:
	FUZZTIME=$(FUZZTIME) ./scripts/fuzz.sh

## e2e: standalone end-to-end tests (real binary, fake Slurm commands)
e2e:
	$(GO) test -tags e2e -race -count=1 ./test/e2e/

## e2e-live: end-to-end tests against the real Slurm commands on this machine
##           (set SLURM_MCP_E2E_PARTITION, SLURM_MCP_E2E_NODE, ... to enable more)
e2e-live:
	SLURM_MCP_E2E_LIVE=1 $(GO) test -tags e2e -count=1 -v -run '^TestLive' ./test/e2e/

## e2e-live-cluster: start the test cluster and run the live suite in it
e2e-live-cluster:
	./deploy/test-cluster/run-live-e2e.sh

## cluster-up: start the single-node test cluster (FOR TESTING ONLY)
cluster-up:
	cd deploy/test-cluster && docker compose up -d --build --wait

## cluster-smoke: check the test cluster runs jobs
cluster-smoke:
	./deploy/test-cluster/smoke-test.sh

## cluster-down: stop the test cluster and delete its data
cluster-down:
	cd deploy/test-cluster && docker compose down -v

## lint: formatting, vet, golangci-lint, license headers
lint: fmt-check vet license-check
	$(GOLANGCI) run ./...

## fmt: rewrite sources with gofmt and goimports
fmt:
	$(GOLANGCI) fmt ./...

## fmt-check: fail if any file needs gofmt/goimports
fmt-check:
	@out="$$($(GOLANGCI) fmt --diff ./... 2>&1)"; \
	if [ -n "$$out" ]; then echo "$$out"; echo "run 'make fmt'"; exit 1; fi

## vet: go vet (including the e2e-tagged tests)
vet:
	$(GO) vet ./...
	$(GO) vet -tags e2e ./test/...

## license-check: every .go file must carry the MPL-2.0 header
license-check:
	./scripts/check-license-headers.sh

## workarounds: list every WORKAROUND marker and check the docs list them
workarounds:
	./scripts/list-workarounds.sh --check

## vuln: govulncheck
vuln:
	govulncheck ./...

## tidy-check: fail if go.mod/go.sum are not tidy
tidy-check:
	$(GO) mod tidy -diff

## clean: remove build outputs
clean:
	rm -rf -- ./$(BIN_DIR) ./$(COVER_FILE)

## help: list targets
help:
	@grep -E '^## ' $(MAKEFILE_LIST) | sed 's/^## //'
