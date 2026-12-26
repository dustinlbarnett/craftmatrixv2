#!/bin/sh
# The end-to-end test: installs the control plane as the install guide says,
# connects two clean hosts and runs servers on them through the console.
# Needs Docker, Node.js and root. It uses the ports 80 and 443, and removes
# everything it made. CM_TEST_KEEP=1 leaves it running instead.
set -eu
cd "$(dirname "$0")/../.."
[ "$(id -u)" = 0 ] || { echo "Run this as root" >&2; exit 1; }
[ ! -e deploy/.env ] || { echo "A control plane is installed from this folder. The test would delete it, so it stops here" >&2; exit 1; }

clean() {
	deploy/test/hosts.sh down
	./craftmatrix uninstall --yes --delete-data >/dev/null 2>&1 || true
	rm -f backups/e2e.tar.gz
}
[ -n "${CM_TEST_KEEP:-}" ] || trap clean EXIT INT TERM

address=$(docker network inspect -f '{{(index .IPAM.Config 0).Gateway}}' bridge)
deploy/test/hosts.sh up
./craftmatrix install --yes --address "$address"
cd web
CRAFTMATRIX_URL=https://$address npx playwright test --config playwright.live.config.ts "$@"
