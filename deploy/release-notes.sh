#!/bin/sh
# Prints the section of CHANGELOG.md about a version.
# Usage: deploy/release-notes.sh <version>
set -eu
[ $# = 1 ] || { echo "Usage: $0 <version>" >&2; exit 2; }
awk -v want="$1" '/^## / { here = $2 == want; next } here' "$(dirname "$0")/../CHANGELOG.md"
