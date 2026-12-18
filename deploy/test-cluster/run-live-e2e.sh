#!/usr/bin/env bash
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.
#
# Runs the live end-to-end suite against the test cluster: builds
# slurm-mcp and the e2e test binary, starts the cluster, runs the smoke
# test, copies both binaries into the slurmctld container and runs the
# suite there (as root, so the node admin tests can drain and resume c1).
#
#   ./run-live-e2e.sh                  # debian:trixie (Slurm 24.11)
#   SLURM_BASE_IMAGE=ubuntu:24.04 SLURM_IMAGE_TAG=ubuntu-24-04 ./run-live-e2e.sh
#   KEEP_CLUSTER=1 ./run-live-e2e.sh   # leave the cluster running afterwards
#
# FOR TESTING ONLY: see README.md.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/../.." && pwd)"
build="$(mktemp -d)"

cd "$here"
cleanup() {
	status=$?
	if [ "$status" -ne 0 ]; then
		echo "== cluster logs (last 40 lines per service)" >&2
		docker compose logs --tail=40 >&2 || true
	fi
	if [ "${KEEP_CLUSTER:-0}" != "1" ]; then
		docker compose down -v >/dev/null 2>&1 || true
	fi
	rm -rf -- "$build"
	exit "$status"
}
trap cleanup EXIT

# The binaries run inside the containers, which have the host's
# architecture.
echo "== building slurm-mcp and the e2e tests"
(cd "$root" && CGO_ENABLED=0 GOOS=linux go build -o "$build/slurm-mcp" ./cmd/slurm-mcp)
(cd "$root" && CGO_ENABLED=0 GOOS=linux go test -c -tags e2e -o "$build/e2e.test" ./test/e2e)

echo "== starting the test cluster"
docker compose up -d --build --wait
./smoke-test.sh

docker compose exec -T slurmctld mkdir -p /opt/slurm-mcp
docker compose cp "$build/slurm-mcp" slurmctld:/opt/slurm-mcp/slurm-mcp
docker compose cp "$build/e2e.test" slurmctld:/opt/slurm-mcp/e2e.test

echo "== running the live e2e suite"
docker compose exec -T -w /work \
	-e SLURM_MCP_E2E_LIVE=1 \
	-e SLURM_MCP_E2E_BINARY=/opt/slurm-mcp/slurm-mcp \
	-e SLURM_MCP_E2E_PARTITION="${SLURM_MCP_E2E_PARTITION:-debug}" \
	-e SLURM_MCP_E2E_NODE="${SLURM_MCP_E2E_NODE:-c1}" \
	-e SLURM_MCP_E2E_ALLOW_NODE_ADMIN="${SLURM_MCP_E2E_ALLOW_NODE_ADMIN:-1}" \
	-e SLURM_MCP_E2E_ARGS="${SLURM_MCP_E2E_ARGS:-}" \
	slurmctld /opt/slurm-mcp/e2e.test -test.v -test.count=1 -test.run '^TestLive' "$@"
