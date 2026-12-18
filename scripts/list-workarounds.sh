#!/usr/bin/env bash
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.
#
# Lists every WORKAROUND marker ("// WORKAROUND:" in Go, "# WORKAROUND:" in
# shell scripts, Dockerfiles and YAML), one per line as file:line: text.
# With --check, also fails if a marker's file is not mentioned in
# docs/design-decisions.md, so the list there stays complete.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

markers="$(grep -rnE --include='*.go' --include='*.sh' --include='Dockerfile' --include='*.yml' --include='*.yaml' \
	--exclude-dir=.git -e '(//|#) WORKAROUND:' . | grep -v '^\./scripts/list-workarounds\.sh:' | sed 's#^\./##' || true)"
if [[ -z "$markers" ]]; then
	echo "no WORKAROUND markers found"
	exit 0
fi
echo "$markers"
echo "$(echo "$markers" | wc -l) WORKAROUND marker(s)"

if [[ "${1:-}" == "--check" ]]; then
	status=0
	while IFS=: read -r file _; do
		if ! grep -qF "$file" docs/design-decisions.md; then
			echo "WORKAROUND in $file is not listed in docs/design-decisions.md" >&2
			status=1
		fi
	done <<<"$markers"
	exit $status
fi
