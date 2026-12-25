# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.
#
# Builds slurm-mcp for Linux on amd64 and arm64 inside a container, so a
# developer needs only a Docker engine (docs/design-decisions.md, "Docker
# build"). Run it through scripts/docker-build.sh (or `make docker-build`),
# which copies the binaries out to dist/docker/.
#
# The Go image is pinned by digest and matches the toolchain line in go.mod.
# GOTOOLCHAIN=local stops the go command from downloading a different
# toolchain, so the pinned image is what builds. The builder runs on the
# host's own architecture (BUILDPLATFORM): Go cross-compiles pure-Go code
# (CGO_ENABLED=0) to every target without emulation.

FROM --platform=$BUILDPLATFORM docker.io/library/golang:1.27.5-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS build

ENV CGO_ENABLED=0 GOTOOLCHAIN=local GOFLAGS=-mod=readonly

WORKDIR /src

# Download modules in their own layer, so source edits don't refetch them.
# go mod verify checks the downloads against go.sum.
COPY go.mod go.sum ./
RUN go mod download && go mod verify

# Only what the binary is built from, so edits to docs, tests or fixtures
# don't invalidate the build cache.
COPY cmd/ cmd/
COPY internal/ internal/
COPY LICENSE ./

# VERSION comes from the wrapper script (git describe on the host), since
# .git is not sent into the build.
ARG VERSION=dev
# Override with --build-arg PLATFORMS="..." (the script passes $PLATFORMS).
# Linux only: slurm-mcp needs the Slurm client commands. Same pair as the
# GoReleaser releases.
ARG PLATFORMS="linux/amd64 linux/arm64"

RUN set -eu; \
    mkdir -p /out; \
    for p in $PLATFORMS; do \
        os=${p%/*}; arch=${p#*/}; \
        echo "build $os/$arch"; \
        GOOS=$os GOARCH=$arch go build -trimpath -buildvcs=false \
            -ldflags "-s -w -X main.version=$VERSION" \
            -o "/out/slurm-mcp-$os-$arch" ./cmd/slurm-mcp; \
    done; \
    cp LICENSE /out/; \
    cd /out && sha256sum slurm-mcp-* > SHA256SUMS

# The artifacts alone, in an empty image the script copies them out of.
FROM scratch AS artifacts
COPY --from=build /out/ /out/
