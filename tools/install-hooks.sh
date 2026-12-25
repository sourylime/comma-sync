#!/usr/bin/env bash
# Puts the privacy check in front of every commit and push in this copy of the repository.
# Run it once after cloning or copying the project to another computer, and again whenever
# tools/privacy_check.py changes:   bash tools/install-hooks.sh
#
# The hooks use their own copy of the check, so they also work on branches that don't have
# this folder. Git doesn't clone hooks, which is why this step exists.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$here/.."
custom="$(git config --get core.hooksPath || true)"
[ -z "$custom" ] || { echo "core.hooksPath is set to '$custom', so Git would ignore these hooks. Unset it first." >&2; exit 1; }
hooks="$(git rev-parse --git-common-dir)/hooks"
mkdir -p "$hooks"
for h in pre-commit commit-msg pre-push; do
  if [ -e "$hooks/$h" ] && ! grep -q 'privacy_check.py' "$hooks/$h"; then
    echo "$hooks/$h already exists and isn't ours. Move it away first." >&2; exit 1
  fi
done
cp "$here/privacy_check.py" "$hooks/privacy_check.py"
write() { printf '#!/bin/sh\n# Installed by tools/install-hooks.sh\nexec python3 "$(dirname "$0")/privacy_check.py" %s\n' "$2" > "$hooks/$1"; chmod +x "$hooks/$1"; }
write pre-commit 'staged'
write commit-msg 'message "$1"'
write pre-push   'push "$1"'
echo "Privacy hooks installed in $hooks"
top="$(dirname "$(cd "$hooks/.." && pwd)")"
[ -s "$top/plan/private-terms.txt" ] || echo "Note: plan/private-terms.txt is missing. Pushes are refused until it's there." >&2
