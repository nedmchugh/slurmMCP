#!/usr/bin/env bash
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.
#
# Captures real Slurm command output into testdata/slurm-<version>/ for use
# as parser fixtures and by the fake Slurm binaries.
#
# It starts a test cluster (with an extra never-running node c2 and a second
# partition), drives it through a series of states, and for each command
# records stdout (<name>.out), stderr (<name>.err, only if non-empty) and the
# exit code (<name>.rc, only if non-zero).
#
# Usage: ./capture-fixtures.sh [BASE_IMAGE]   (default debian:trixie)
#
# The text-mode format strings below must match internal/slurm/commands.go;
# a unit test checks that they do.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="$(cd "$here/../.." && pwd)"
base_image="${1:-debian:trixie}"
tag="$(echo "$base_image" | tr ':/.' '---')"
project="slurmfix-$tag"

# --- formats: keep in sync with internal/slurm/commands.go ---------------
NODE_FORMAT='%N|%R|%T|%C|%m|%e|%O|%n|%o|%f|%G|%u|%H|%E'
JOB_FORMAT='%i|%A|%F|%K|%u|%a|%P|%T|%M|%l|%D|%C|%V|%S|%N|%r|%j'
SACCT_FIELDS='JobID,JobIDRaw,User,Account,Partition,State,ExitCode,Elapsed,ElapsedRaw,Timelimit,NNodes,NCPUS,NodeList,Submit,Start,End,Reason,JobName'
# -------------------------------------------------------------------------

compose() {
	SLURM_BASE_IMAGE="$base_image" SLURM_IMAGE_TAG="$tag" TEST_CLUSTER_EXTRA_NODES=1 \
		docker compose --project-directory "$here" -f "$here/compose.yaml" -p "$project" "$@"
}
ctl() { compose exec -T "${SVC:-slurmctld}" "$@"; }
as_user() { ctl runuser -u testuser -- bash -c "cd /work && $1"; }

# cap NAME CMD...: run CMD in the slurmctld container, record its output.
cap() {
	local name="$1"
	shift
	local rc=0
	ctl "$@" >"$out/$name.out" 2>"$out/$name.err" || rc=$?
	[[ -s "$out/$name.err" ]] || rm -f "$out/$name.err"
	if ((rc != 0)); then echo "$rc" >"$out/$name.rc"; fi
	printf '%-28s rc=%-3s %s\n' "$name" "$rc" "$*" >>"$out/COMMANDS.txt"
}

wait_state() { # jobid state timeout
	local i
	for ((i = 0; i < $3; i++)); do
		if ctl squeue -h -j "$1" -t all -o %T 2>/dev/null | grep -qx "$2"; then return 0; fi
		sleep 1
	done
	echo "job $1 did not reach $2" >&2
	return 1
}

wait_gone() { # jobid timeout: until no longer pending/running
	local i
	for ((i = 0; i < $2; i++)); do
		if [[ -z "$(ctl squeue -h -j "$1" -o %T 2>/dev/null)" ]]; then return 0; fi
		sleep 1
	done
	echo "job $1 still active" >&2
	return 1
}

echo "starting cluster from $base_image ..."
compose down -v >/dev/null 2>&1 || true
compose up -d --build --wait

version="$(ctl sinfo --version | grep -oE '[0-9]+\.[0-9]+' | head -n 1)"
out="$root/testdata/slurm-$version"
rm -rf -- "$out"
mkdir -p "$out"
echo "# Captured $(date -u +%Y-%m-%dT%H:%M:%SZ) from $base_image by deploy/test-cluster/capture-fixtures.sh" >"$out/COMMANDS.txt"
cap version sinfo --version

# Wait for c1 to register.
for _ in $(seq 60); do ctl sinfo -h -n c1 -o %T | grep -q idle && break; sleep 1; done

ctl scontrol update NodeName=c2 State=DOWN Reason="slurmd not running | test"

# Finished jobs, for sacct.
ok=$(as_user "sbatch --parsable -J ok --wrap hostname")
fail=$(as_user "sbatch --parsable -J fails --wrap 'exit 3'")
cancelled=$(as_user "sbatch --parsable -J cancelme --wrap 'sleep 600'")
wait_state "$cancelled" RUNNING 60
ctl scancel "$cancelled"
wait_gone "$ok" 60
wait_gone "$fail" 60
wait_gone "$cancelled" 60

# Active jobs: one running job and a three-task array fill c1's 4 CPUs.
running=$(as_user "sbatch --parsable -J sleeper --time=1-00:00:00 --wrap 'sleep 600'")
array=$(as_user "sbatch --parsable -J 'array job' --array=1-3 --wrap 'sleep 600'")
wait_state "$running" RUNNING 60
wait_state "${array}_3" RUNNING 60
weird=$(as_user "sbatch --parsable -J 'weird | name' --wrap 'sleep 600'")
held=$(as_user "sbatch --parsable --hold -J held --wrap 'sleep 600'")
twonode=$(as_user "sbatch --parsable -p long -N2 -J two-nodes --wrap 'sleep 600'")
sleep 3
echo "jobs: ok=$ok fail=$fail cancelled=$cancelled running=$running array=$array weird=$weird held=$held twonode=$twonode" >>"$out/COMMANDS.txt"

# Drain c1 while it is busy: MIXED/ALLOCATED+DRAIN ("draining").
ctl scontrol update NodeName=c1 State=DRAIN Reason="maintenance: disk | replace"
sleep 2

since="$(date -d '-1 day' +%Y-%m-%dT%H:%M:%S)"

cap ping scontrol ping
cap nodes-json scontrol --json show nodes
cap nodes-text sinfo -N -h -o "$NODE_FORMAT"
cap node-c1-json scontrol --json show node c1
cap node-c1-text sinfo -N -h -n c1 -o "$NODE_FORMAT"
cap node-c2-json scontrol --json show node c2
cap node-c2-text sinfo -N -h -n c2 -o "$NODE_FORMAT"
cap sinfo-json sinfo --json
cap jobs-json squeue --json --all
cap jobs-text squeue -h --all -o "$JOB_FORMAT"
cap jobs-user-text squeue -h --all -u testuser -p debug -t RUNNING -o "$JOB_FORMAT"
cap job-running-json squeue --json --all -j "$running"
cap job-running-text squeue -h --all -j "$running" -o "$JOB_FORMAT"
cap job-arraytask-json squeue --json --all -j "${array}_2"
cap job-arraytask-text squeue -h --all -j "${array}_2" -o "$JOB_FORMAT"
cap job-pending-json squeue --json --all -j "$weird"
cap job-pending-text squeue -h --all -j "$weird" -o "$JOB_FORMAT"
cap scontrol-job-json scontrol --json show job "$running"
cap sacct-json sacct --json -a -X -S "$since"
cap sacct-text sacct -n -P -X -a -S "$since" -o "$SACCT_FIELDS"
cap sacct-job-json sacct --json -X -j "$fail"
cap sacct-job-text sacct -n -P -X -j "$fail" -o "$SACCT_FIELDS"
cap sacct-health sacct -n -P -X -a -S now -E now -o JobID

# Error cases.
cap err-squeue-badjob squeue -h -j 999999 -o "$JOB_FORMAT"
cap err-squeue-badjob-json squeue --json -j 999999
cap err-sacct-badjob sacct -n -P -X -j 999999 -o "$SACCT_FIELDS"
cap err-scontrol-badnode scontrol --json show node nosuch
cap err-sinfo-badnode sinfo -N -h -n nosuch -o "$NODE_FORMAT"
# scancel exits 0 without a message for an unknown job ID (every release
# recorded so far), which is why cancel_job checks the job exists first.
cap scancel-unknown-job scancel 999999
cap err-sbatch-badpart runuser -u testuser -- bash -c "cd /work && sbatch --parsable -p nosuch --wrap true"
cap err-drain-perm runuser -u testuser -- scontrol update NodeName=c1 State=DRAIN Reason=test
cap err-update-badnode scontrol update NodeName=nosuch State=RESUME

# Successful actions (stdout of each).
cap sbatch-ok runuser -u testuser -- bash -c "cd /work && sbatch --parsable -J fixture --wrap true"
cap scancel-ok scancel "$held"
cap resume-ok scontrol update NodeName=c1 State=RESUME
ctl scontrol update NodeName=c1 State=DRAIN Reason="maintenance: disk | replace"

# Cancel everything: c1 becomes IDLE+DRAIN ("drained").
ctl scancel -u testuser
for j in "$running" "$array" "$weird" "$twonode"; do wait_gone "$j" 60 || true; done
sleep 2
cap nodes-drained-json scontrol --json show nodes
cap nodes-drained-text sinfo -N -h -o "$NODE_FORMAT"

ctl scontrol update NodeName=c1 State=RESUME
sleep 2
cap nodes-idle-json scontrol --json show nodes
cap nodes-idle-text sinfo -N -h -o "$NODE_FORMAT"
cap jobs-empty-json squeue --json --all
cap jobs-empty-text squeue -h --all -o "$JOB_FORMAT"

# slurmdbd down: accounting fails, everything else works.
compose stop slurmdbd
cap err-sacct-dbd-down sacct -n -P -X -a -S "$since" -o "$SACCT_FIELDS"
cap err-sacct-dbd-down-json sacct --json -a -X -S "$since"
compose start slurmdbd

# Controller hung (paused: connections are accepted but never answered),
# then stopped. Commands run on c1, which stays up.
ctl_down_caps() { # prefix
	SVC=c1 cap "$1-squeue" squeue -h -o "$JOB_FORMAT"
	SVC=c1 cap "$1-squeue-json" squeue --json
	SVC=c1 cap "$1-sinfo" sinfo -N -h -o "$NODE_FORMAT"
	SVC=c1 cap "$1-ping" scontrol ping
	SVC=c1 cap "$1-scontrol-json" scontrol --json show nodes
}
compose pause slurmctld
ctl_down_caps err-ctld-hung
compose unpause slurmctld
compose stop slurmctld
ctl_down_caps err-ctld-down
compose start slurmctld

echo "fixtures written to ${out#"$root"/}"
compose down -v
