#!/bin/sh
# Builds images that boot systemd, as clean hosts for TestInstaller:
#   cm-host-<name> for each supported Linux version
# Usage: ./build.sh [image...]   (http_proxy and https_proxy are passed on)
set -eu
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
[ $# -gt 0 ] || set -- ubuntu:24.04 ubuntu:26.04 debian:12 debian:13 rockylinux/rockylinux:9 rockylinux/rockylinux:10

cat >"$work/boot" <<'EOF'
#!/bin/sh
# Containers share the boot id of their machine. Give each start its own, so
# that a restarted container looks like a rebooted host. Only the agent sees it,
# because Podman cannot start containers with a mount inside /proc.
cat /proc/sys/kernel/random/uuid >/boot-id
mkdir -p /etc/systemd/system/craftmatrix-agent.service.d
printf '[Service]\nBindReadOnlyPaths=/boot-id:/proc/sys/kernel/random/boot_id\n' >/etc/systemd/system/craftmatrix-agent.service.d/test.conf
# Current systemd needs cgroups v2, also on a machine that still has v1. There,
# v2 has no controllers, so Podman must not ask for its default process limit.
if [ ! -e /sys/fs/cgroup/cgroup.controllers ]; then
	umount -R /sys/fs/cgroup 2>/dev/null
	mount -t cgroup2 none /sys/fs/cgroup
	mkdir -p /etc/containers/containers.conf.d
	printf '[containers]\npids_limit = 0\n' >/etc/containers/containers.conf.d/test.conf
fi
# A private address that the outer Docker does not know, because it would guard
# one that it gave out itself.
[ -z "${CM_ADDRESS:-}" ] || ip address add "$CM_ADDRESS" dev eth1
# As on a real host.
mount --make-rshared /
exec /sbin/init
EOF
chmod 755 "$work/boot"
for image in "$@"; do
	name=cm-host-$(echo "${image##*/}" | tr -d ':')
	case $image in
	rocky*) setup='dnf install -y -q systemd procps-ng iproute kmod util-linux && dnf clean all && setcap cap_setuid=ep /usr/bin/newuidmap && setcap cap_setgid=ep /usr/bin/newgidmap' ;; # the base image lost them
	*) setup='apt-get -q update && DEBIAN_FRONTEND=noninteractive apt-get -q -y install systemd systemd-sysv dbus libpam-systemd curl ca-certificates procps iproute2 kmod' ;;
	esac
	cat >"$work/Dockerfile" <<EOF
FROM docker.io/$image
RUN $setup
RUN systemctl mask systemd-resolved systemd-networkd systemd-timesyncd systemd-udevd
COPY boot /boot.sh
STOPSIGNAL SIGRTMIN+3
CMD ["/boot.sh"]
EOF
	docker build -q --network host --build-arg "http_proxy=${http_proxy:-}" --build-arg "https_proxy=${https_proxy:-}" -t "$name" "$work"
done
