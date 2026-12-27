#!/bin/sh
# Checks which visitor address Caddy passes to the API, with and without
# Cloudflare's proxy in front. Needs Docker. The addresses exist only in networks
# that this test makes and removes, and nothing goes to Cloudflare.
set -eu
cd "$(dirname "$0")/../.."
image=caddy:2-alpine

clean() {
	docker rm -f cm-cf-caddy cm-cf-api >/dev/null 2>&1 || true
	docker network rm cm-cf-proxy cm-cf-direct >/dev/null 2>&1 || true
}
trap clean EXIT INT TERM
clean

# The first network is part of Cloudflare's addresses, the second is not.
docker network create --internal --subnet 198.41.255.240/28 cm-cf-proxy >/dev/null
docker network create --internal --subnet 203.0.113.0/28 cm-cf-direct >/dev/null

# In place of the API, something that answers with the address it was told.
docker run -d --name cm-cf-api --network cm-cf-direct --network-alias api "$image" \
	sh -c 'printf ":8080\nrespond \"{header.X-Forwarded-For}\"\n" >/tmp/Caddyfile && exec caddy run --config /tmp/Caddyfile' >/dev/null
docker create --name cm-cf-caddy --network cm-cf-direct --network-alias panel.test \
	-e CRAFTMATRIX_HOST=panel.test -e CRAFTMATRIX_CERTIFICATE=private -e CRAFTMATRIX_PUBLIC_URL=https://panel.test \
	-v "$PWD/deploy/Caddyfile:/etc/caddy/Caddyfile:ro" "$image" >/dev/null
docker network connect --alias panel.test cm-cf-proxy cm-cf-caddy
docker start cm-cf-caddy >/dev/null

# ask <network> <address of the sender> <url> <header>...
ask() {
	network=$1 ip=$2 url=$3
	shift 3
	for h in "$@"; do set -- "$@" --header "$h"; shift; done
	docker run --rm --network "$network" --ip "$ip" "$image" wget -q -T 5 -O - --no-check-certificate "$@" "$url"
}

failed=''
# expect <address> <what is tested> <arguments of ask>
expect() {
	want=$1 what=$2
	shift 2
	got=$(ask "$@") || got='no answer'
	if [ "$got" = "$want" ]; then echo "ok: $what"; else
		echo "FAILED: $what: the API was told \"$got\" and not $want" >&2
		failed=1
	fi
}

api=https://panel.test/api/v1/setup
tries=0
until ask cm-cf-direct 203.0.113.9 "$api" >/dev/null 2>&1; do
	tries=$((tries + 1))
	[ "$tries" -lt 20 ] || { docker logs cm-cf-caddy; exit 1; }
	sleep 1
done
expect 192.0.2.7 "a visitor through Cloudflare" cm-cf-proxy 198.41.255.250 "$api" "CF-Connecting-IP: 192.0.2.7" "X-Forwarded-For: 192.0.2.7"
expect 2001:db8::7 "a visitor through Cloudflare with IPv6" cm-cf-proxy 198.41.255.250 "$api" "CF-Connecting-IP: 2001:db8::7"
expect 192.0.2.7 "one who sent a made-up address to Cloudflare" cm-cf-proxy 198.41.255.250 "$api" "CF-Connecting-IP: 192.0.2.7" "X-Forwarded-For: 1.2.3.4, 192.0.2.7"
expect 192.0.2.7 "a download over plain HTTP" cm-cf-proxy 198.41.255.250 http://panel.test/api/v1/install/install.sh "CF-Connecting-IP: 192.0.2.7"
expect 203.0.113.9 "a direct visitor" cm-cf-direct 203.0.113.9 "$api"
expect 203.0.113.9 "a direct visitor with made-up addresses" cm-cf-direct 203.0.113.9 "$api" "CF-Connecting-IP: 1.2.3.4" "X-Forwarded-For: 1.2.3.4"
[ -z "$failed" ] || exit 1
echo "Visitor addresses are right"
