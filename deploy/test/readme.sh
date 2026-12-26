#!/bin/sh
# Runs the Compose file and the commands of the main README, exactly as they are
# there except for the address. Needs Docker, root and the ports 80 and 443, or
# others in CM_TEST_HTTP_PORT and CM_TEST_HTTPS_PORT.
set -eu
cd "$(dirname "$0")/../.."
[ "$(id -u)" = 0 ] || { echo "Run this as root" >&2; exit 1; }
[ -z "$(docker volume ls -q -f name='^craftmatrix_')" ] || { echo "A control plane is installed on this machine. The test would delete it, so it stops here" >&2; exit 1; }

# block <language> <number>: a code block of the section about Compose.
block() {
	awk -v start="\`\`\`$1" -v want="$2" '
		/^### With your own Compose file/ { here = 1 }
		inside && /^```$/ { inside = 0 }
		inside && n == want
		here && $0 == start { inside = 1; n++ }' README.md
}

folder=$(mktemp -d)
clean() {
	(cd "$folder" && docker compose down --volumes >/dev/null 2>&1) || true
	rm -rf "$folder"
}
trap clean EXIT INT TERM

address=$(docker network inspect -f '{{(index .IPAM.Config 0).Gateway}}' bridge)
https=${CM_TEST_HTTPS_PORT:-443} http=${CM_TEST_HTTP_PORT:-80}
block yaml 1 | sed "s/- \"443:/- \"$https:/; s/- \"80:/- \"$http:/" >"$folder/compose.yaml"
block sh 1 | sed "s/192\.168\.1\.10/$address/" >"$folder/settings.sh"
block sh 2 | sed 's/sudo //' >"$folder/start.sh"
[ -s "$folder/start.sh" ] || { echo "The README has no such section" >&2; exit 1; }
cd "$folder"
sh -eu settings.sh
sh -eu start.sh | tee out
token=$(sed -n 's/.*setup_token=\([A-Z0-9]*\).*/\1/p' out)

# The console, the installer for hosts, and the first admin.
# Caddy may need a moment more, because it has no health check.
curl -ksSf --retry 10 --retry-delay 1 --retry-connrefused "https://$address:$https/" | grep -q '<div id="root">'
curl -sSf "http://$address:$http/api/v1/install/install.sh" | head -n 1 | grep -q '^#!'
curl -ksSf -H 'Content-Type: application/json' -d "{\"setup_token\":\"$token\",\"username\":\"admin\",\"password\":\"$(openssl rand -hex 12)\"}" "https://$address:$https/api/v1/setup" >/dev/null
curl -ksSf "https://$address:$https/api/v1/setup" | grep -q '"needed": *false'
echo "The README works"
