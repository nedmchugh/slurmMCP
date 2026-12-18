# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.
#
# FOR TESTING ONLY. This image bakes in a fixed, publicly known munge key
# and default passwords. Never use it for anything but local testing.
#
# One image serves every role (slurmctld, slurmdbd, slurmd); the role is the
# container command. BASE_IMAGE selects the distribution and so the Slurm
# version: debian:trixie (24.11), ubuntu:24.04 (23.11), ubuntu:22.04 (21.08).
ARG BASE_IMAGE=debian:trixie
FROM ${BASE_IMAGE}

ARG DEBIAN_FRONTEND=noninteractive
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      slurm-client slurmctld slurmd slurmdbd munge \
      procps ca-certificates \
 && (apt-get install -y --no-install-recommends slurm-wlm-mysql-plugin || true) \
 && apt-get clean \
 && rm -rf /var/lib/apt/lists/*

# Fixed test munge key: deterministic so every container of the cluster
# shares it without any key distribution step. INSECURE BY DESIGN.
RUN printf 'slurm-mcp-test-cluster-INSECURE-fixed-munge-key-%04d\n' $(seq 1 32) > /etc/munge/munge.key \
 && chown munge:munge /etc/munge/munge.key \
 && chmod 0400 /etc/munge/munge.key \
 && mkdir -p /run/munge /var/spool/slurmctld /var/spool/slurmd /var/log/slurm /etc/slurm \
 && chown munge:munge /run/munge \
 && chown slurm:slurm /var/spool/slurmctld /var/spool/slurmd /var/log/slurm

# Unprivileged user that submits jobs in tests. Same uid in every container.
RUN useradd --create-home --uid 1001 --shell /bin/bash testuser

COPY config/ /etc/slurm/
COPY entrypoint.sh /usr/local/sbin/entrypoint.sh
RUN chown slurm:slurm /etc/slurm/slurmdbd.conf && chmod 0600 /etc/slurm/slurmdbd.conf \
 && chmod 0755 /usr/local/sbin/entrypoint.sh

ENV SLURM_CONF=/etc/slurm/slurm.conf
ENTRYPOINT ["/usr/local/sbin/entrypoint.sh"]
CMD ["slurmctld"]
