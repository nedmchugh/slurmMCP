#!/usr/bin/env bash
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.
#
# FOR TESTING ONLY. Starts munged, then the Slurm daemon named by $1 in the
# foreground. Any other command is run as given (after munged starts).
set -euo pipefail

# Optional extra configuration for fixture capture: a second node that never
# runs slurmd (it shows as DOWN*) and a second partition.
if [[ "${TEST_CLUSTER_EXTRA_NODES:-0}" == "1" ]] && ! grep -q '^NodeName=c2' /etc/slurm/slurm.conf; then
	cat >>/etc/slurm/slurm.conf <<'CONF'
NodeName=c2 NodeAddr=127.0.0.2 CPUs=4 RealMemory=1000 State=UNKNOWN
PartitionName=long Nodes=c1,c2 MaxTime=7-00:00:00 State=UP
CONF
	sed -i 's/^PartitionName=debug Nodes=c1 /PartitionName=debug Nodes=c1,c2 /' /etc/slurm/slurm.conf
fi

# WORKAROUND: containers have neither systemd nor a writable cgroup tree,
# but slurmd (22.05 and later) initialises a cgroup plugin at startup even
# when no configured plugin uses cgroups, and fails. 24.05 and later accept
# CgroupPlugin=disabled. For 22.05-24.04 we name cgroup/v1, which loads
# without touching the (absent) v1 hierarchy and is never used, because
# proctrack/linuxproc and task/none are configured. The clean alternative,
# running slurmd privileged with a delegated cgroup tree, was rejected: it
# makes the test cluster need privileged containers. 21.08 needs no file.
slurm_ver="$(sinfo --version | grep -oE '[0-9]+\.[0-9]+' | head -n 1)"
ver_ge() { [[ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | head -n 1)" == "$2" ]]; }
if ver_ge "$slurm_ver" 24.05; then
	echo "CgroupPlugin=disabled" >/etc/slurm/cgroup.conf
elif ver_ge "$slurm_ver" 22.05; then
	echo "CgroupPlugin=cgroup/v1" >/etc/slurm/cgroup.conf
fi

mkdir -p /work && chmod 1777 /work
runuser -u munge -- /usr/sbin/munged

wait_for_port() { # host port timeout-seconds
	local i
	for ((i = 0; i < $3; i++)); do
		if (exec 3<>"/dev/tcp/$1/$2") 2>/dev/null; then return 0; fi
		sleep 1
	done
	echo "timed out waiting for $1:$2" >&2
	return 1
}

case "${1:-}" in
slurmdbd)
	wait_for_port mariadb 3306 120
	exec slurmdbd -D
	;;
slurmctld)
	wait_for_port slurmdbd 6819 120
	# Older releases do not register the cluster in slurmdbd by themselves.
	sacctmgr -i add cluster testcluster >/dev/null 2>&1 || true
	exec slurmctld -D -i
	;;
slurmd)
	wait_for_port slurmctld 6817 120
	exec slurmd -D -N "$(hostname -s)"
	;;
*)
	exec "$@"
	;;
esac
