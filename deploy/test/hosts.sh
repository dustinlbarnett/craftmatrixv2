#!/bin/sh
# Starts or removes two clean game hosts for the end-to-end test. Each is a
# container that boots systemd, on a private network that both share. Their
# agents use the ports 19443 and 29443 of this machine.
#   ./hosts.sh up | load <one|two> | down
# load does nothing, unless CM_TEST_SERVER_IMAGE and CM_TEST_PROXY_IMAGE name
# images from cmd/agent/testdata/images. They then take the place of the real
# ones on that host, for a machine whose containers cannot download.
# CM_TEST_APT_PROXY is an optional proxy for packages, as http://address:port.
set -eu
cd "$(dirname "$0")/../.."
image=${CM_TEST_HOST_IMAGE:-cm-host-ubuntu24.04}
network=cm-e2e

down() {
	docker rm -fv cm-e2e-one cm-e2e-two >/dev/null 2>&1 || true
	docker network rm "$network" >/dev/null 2>&1 || true
}

case ${1:-} in
down) down ;;
load)
	[ -n "${CM_TEST_SERVER_IMAGE:-}" ] || exit 0
	server=docker.io/itzg/minecraft-server:java25 proxy=docker.io/itzg/mc-proxy:java25
	docker tag "$CM_TEST_SERVER_IMAGE" "$server"
	docker tag "$CM_TEST_PROXY_IMAGE" "$proxy"
	engine=docker
	if docker exec "cm-e2e-$2" sh -c '! command -v docker >/dev/null'; then
		# shellcheck disable=SC2016 # the host fills it in
		engine='cd / && runuser -u craftmatrix -- env HOME=/var/lib/craftmatrix XDG_RUNTIME_DIR=/run/user/$(id -u craftmatrix) podman'
	fi
	docker save "$server" "$proxy" | docker exec -i "cm-e2e-$2" sh -c "$engine load"
	[ "$engine" = docker ] || for i in "$server" "$proxy"; do # Podman gives them another name
		docker exec "cm-e2e-$2" sh -c "$engine tag localhost/${i#docker.io/} $i"
	done
	;;
up)
	down
	docker image inspect "$image" >/dev/null 2>&1 || cmd/agent/testdata/hosts/build.sh ubuntu:24.04 >/dev/null
	docker network create --subnet 10.98.0.0/24 "$network" >/dev/null
	n=1
	for name in one two; do
		# The control plane's container reaches the agent at the published port,
		# because Docker keeps its networks apart.
		docker create --name "cm-e2e-$name" -p "${n}9443:${n}9443" --hostname "$name" --privileged --cgroupns=private --tmpfs /run --tmpfs /tmp:exec \
			-e "CM_ADDRESS=10.98.0.${n}0/24" -v /var/lib/docker -v /var/lib/containerd -v /var/lib/craftmatrix "$image" >/dev/null
		docker network connect --ip "10.98.0.${n}1" "$network" "cm-e2e-$name"
		docker start "cm-e2e-$name" >/dev/null
		# udev does this on a real host, at every start. Rootless Podman needs it for its network.
		docker exec "cm-e2e-$name" sh -c 'echo "z /dev/net/tun 0666" >/etc/tmpfiles.d/tun.conf && chmod 666 /dev/net/tun'
		[ -z "${CM_TEST_APT_PROXY:-}" ] || docker exec "cm-e2e-$name" sh -c "sed -i s,http://,https://,g /etc/apt/sources.list.d/*.sources
			echo 'Acquire::https::Proxy \"$CM_TEST_APT_PROXY\";' >/etc/apt/apt.conf.d/99proxy"
		n=$((n + 1))
	done
	;;
*)
	echo "Usage: $0 up | load <one|two> | down" >&2
	exit 2
	;;
esac
