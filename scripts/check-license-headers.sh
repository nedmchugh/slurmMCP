#!/usr/bin/env bash
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.
#
# Fails if any .go file in the repository does not start with the MPL-2.0
# header. Run from anywhere; it checks the repository containing this script.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
expected=$'// This Source Code Form is subject to the terms of the Mozilla Public\n// License, v. 2.0. If a copy of the MPL was not distributed with this\n// file, You can obtain one at https://mozilla.org/MPL/2.0/.'

missing=0
checked=0
while IFS= read -r -d '' f; do
	checked=$((checked + 1))
	if [[ "$(head -n 3 "$f")" != "$expected" ]]; then
		echo "missing MPL-2.0 header: ${f#"$root"/}"
		missing=$((missing + 1))
	fi
done < <(find "$root" -name '*.go' -not -path '*/vendor/*' -not -path '*/.git/*' -print0)

if ((missing > 0)); then
	echo "$missing of $checked Go files are missing the MPL-2.0 header" >&2
	exit 1
fi
echo "license headers OK ($checked Go files)"
