#!/bin/sh
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.
#
# Builds slurm-mcp for this Linux machine's architecture and installs it as
# $PREFIX/bin/slurm-mcp, by default /usr/local/bin/slurm-mcp
# (docs/design-decisions.md, "Install script").
#
# The build runs as the invoking user. Root is used for one step only, and
# only when the target directory isn't writable by the user: the copy into
# it, through sudo (or doas). The script checks that it can get root before
# it builds anything, so a missing permission fails in seconds rather than
# after the build.
#
# Usage: scripts/install.sh [--docker | --local]
#   --docker  build inside Docker with scripts/docker-build.sh (default);
#             needs only a Docker engine
#   --local   build with the Go toolchain and make on this machine
#
# Environment: PREFIX (default: /usr/local) chooses where to install, for
# example PREFIX=$HOME/.local on a login node without root; DOCKER
# (default: docker) and GO (default: go) name the tools; VERSION overrides
# the version stamped into the binary.
set -eu

PREFIX=${PREFIX:-/usr/local}
TARGET=$PREFIX/bin/slurm-mcp

die() { echo "install: $*" >&2; exit 1; }

usage() {
	sed -n 's/^# \{0,1\}//; /^Usage:/,/^$/p' "$0" | sed '$d'
}

mode=docker
for arg in "$@"; do
	case $arg in
	--docker) mode=docker ;;
	--local) mode=local ;;
	-h | --help) usage; exit 0 ;;
	*) usage >&2; die "unknown argument '$arg'" ;;
	esac
done

cd "$(dirname "$0")/.."

# 1. The platform. slurm-mcp runs where the Slurm client commands are,
# which is Linux; only amd64 and arm64 are built.
[ "$(uname -s)" = Linux ] ||
	die "slurm-mcp runs on Linux, where the Slurm commands are; this is $(uname -s). Install it on the cluster's login node (see the README)."
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) die "unsupported architecture '$(uname -m)'; supported are amd64 and arm64." ;;
esac
echo "install: platform linux/$arch, mode $mode, target $TARGET"

# 2. Root for the copy, if needed, checked before building. Run as root
# under sudo or doas, the build would run elevated too (and leave root-owned
# files in the checkout), so that is refused. A plain root shell (for
# example in a container) needs no elevation, nor does a target directory
# the user can write (or create).
dir=$(dirname "$TARGET")
if [ "$(id -u)" -eq 0 ]; then
	invoker=${SUDO_USER:-${DOAS_USER:-}}
	if [ -n "$invoker" ] && [ "$invoker" != root ]; then
		die "run this script as $invoker, without sudo or doas: it builds as you and asks for root only to copy the binary into $dir."
	fi
	elevate=
elif mkdir -p "$dir" 2>/dev/null && [ -w "$dir" ]; then
	elevate=
elif command -v sudo >/dev/null 2>&1; then
	elevate=sudo
	echo "install: root is needed to write $TARGET; checking sudo (it may ask for your password)"
	sudo -v || die "this user cannot use sudo, which is needed to write $TARGET. Without root, install elsewhere, for example: PREFIX=\$HOME/.local $0"
elif command -v doas >/dev/null 2>&1; then
	elevate=doas
	echo "install: root is needed to write $TARGET; checking doas (it may ask for your password)"
	doas true || die "this user cannot use doas, which is needed to write $TARGET. Without root, install elsewhere, for example: PREFIX=\$HOME/.local $0"
else
	die "root is needed to write $TARGET, and neither sudo nor doas is installed. Install elsewhere, for example: PREFIX=\$HOME/.local $0"
fi

# 3. The build, as the invoking user.
case $mode in
docker)
	# docker-build.sh checks that the engine is installed and reachable.
	# Only this machine's architecture is built.
	PLATFORMS=linux/$arch scripts/docker-build.sh dist/docker
	bin=dist/docker/slurm-mcp-linux-$arch
	[ -f "$bin" ] || die "the Docker build did not produce $bin."
	# Check the binary against the build's checksum list.
	command -v sha256sum >/dev/null 2>&1 ||
		die "sha256sum is not installed, so $bin cannot be checked."
	want=$(awk -v f="slurm-mcp-linux-$arch" '$2 == f || $2 == "*" f { print $1 }' dist/docker/SHA256SUMS)
	got=$(sha256sum "$bin" | awk '{ print $1 }')
	if [ -z "$want" ] || [ "$want" != "$got" ]; then
		die "checksum mismatch for $bin."
	fi
	;;
local)
	GO=${GO:-go}
	command -v "$GO" >/dev/null 2>&1 ||
		die "'$GO' not found. Install Go (the version in go.mod or later, https://go.dev/dl/), set GO, or use the default Docker build."
	command -v make >/dev/null 2>&1 ||
		die "'make' not found. Install it, or use the default Docker build."
	# GOOS and GOARCH are set explicitly, so a GOOS or GOARCH left in the
	# environment or in go env cannot produce a binary for another machine.
	if [ -n "${VERSION:-}" ]; then
		GOOS=linux GOARCH=$arch make build GO="$GO" VERSION="$VERSION"
	else
		GOOS=linux GOARCH=$arch make build GO="$GO"
	fi
	bin=bin/slurm-mcp
	[ -f "$bin" ] || die "the local build did not produce $bin."
	;;
esac

# The binary must run here before it is installed. It prints its version
# on stderr.
"./$bin" -version >/dev/null 2>&1 || die "$bin does not run on this machine."

# 4. The copy, the only step that may be elevated. install(1) sets the mode
# and replaces an existing file, including one that is currently running.
echo "install: installing $bin as $TARGET"
$elevate mkdir -p "$dir"
$elevate install -m 0755 "$bin" "$TARGET"

echo "install: installed $("$TARGET" -version 2>&1)"
case :$PATH: in
*:"$dir":*) ;;
*) echo "install: note: $dir is not on your PATH." ;;
esac
