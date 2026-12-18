#!/usr/bin/env bash
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.
#
# Checks that the test cluster works: waits for node c1 to be idle, then
# runs `sinfo` and `srun -N1 hostname` inside the cluster. Run it after
# `docker compose up -d --build --wait`, from this directory.
set -euo pipefail
cd "$(dirname "$0")"

compose() { docker compose "$@"; }
in_ctld() { compose exec -T slurmctld "$@"; }

echo "== waiting for node c1 to become idle"
for i in $(seq 1 90); do
	state="$(in_ctld sinfo -h -N -n c1 -o %T 2>/dev/null || true)"
	case "$state" in
	idle* | mixed* | allocated*) break ;;
	esac
	if [ "$i" -eq 90 ]; then
		echo "node c1 did not become idle (state: '${state:-unknown}')" >&2
		compose logs --tail=50 c1 slurmctld >&2
		exit 1
	fi
	sleep 2
done

echo "== sinfo"
in_ctld sinfo

echo "== srun -N1 hostname"
out="$(in_ctld timeout 120 srun -N1 hostname)"
echo "$out"
if [ "$out" != "c1" ]; then
	echo "srun ran on '$out', expected c1" >&2
	exit 1
fi

echo "== accounting"
in_ctld sacct -n -X -o JobID,JobName,State --starttime=now-1hour | tail -n 3

echo "smoke test passed"
