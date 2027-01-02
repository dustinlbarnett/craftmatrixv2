#!/bin/sh
# Checks which version ./craftmatrix takes: a new installation the newest
# release, and an update the next one, or the newest changes on a branch.
# Needs only Git. Docker is replaced by a program that does nothing.
set -eu
cd "$(dirname "$0")/../.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT INT TERM
export GIT_CONFIG_GLOBAL="$work/gitconfig" GIT_CONFIG_SYSTEM=/dev/null
git config --global user.name test
git config --global user.email test@example.com
git config --global init.defaultBranch main
git config --global advice.detachedHead false

# Root, no Docker, and no backup, because only the choice of the version is tested.
mkdir "$work/bin" "$work/origin" "$work/origin/deploy"
# shellcheck disable=SC2016 # for the program, not for here
printf '#!/bin/sh\n[ "$1" != -u ] || { echo 0; exit; }\nexec /usr/bin/id "$@"\n' >"$work/bin/id"
chmod 755 "$work/bin/id"
export PATH="$work/bin:$PATH"
sed 's/^\t*backup$/\t\t:/; s/^\(install\|restore\|start\)() {$/&\n\treturn 0/; s/^get_images() {$/&\n\tCRAFTMATRIX_VERSION=x\n\treturn 0/; s/docker image prune/: &/; s/^\t*compose ps$/\t:/' craftmatrix >"$work/origin/craftmatrix"
chmod 755 "$work/origin/craftmatrix"
cd "$work/origin"
printf '/deploy/.env\n' >.gitignore
git init -q

# change <version> [tag]
change() {
	echo "$1" >deploy/VERSION
	git add .
	git commit -q --allow-empty -m "$1"
	[ -z "${2:-}" ] || git tag "$2"
}
# expect <what is tested> <wanted version>
expect() {
	got=$(./craftmatrix version)
	[ "$got" = "$2" ] || { echo "$1: got $got instead of $2" >&2; exit 1; }
}
copy() {
	cd "$work"
	rm -rf "$work/copy"
	git clone -q "$work/origin" copy
	cd copy
}

change 0.1.0
copy
./craftmatrix install >/dev/null
expect "without a release" 0.1.0-dev.1
cd "$work/origin"
change 0.1.0 v0.1.0
change 0.2.0
copy
./craftmatrix install --main >/dev/null
expect "install --main" 0.2.0-dev.3
./craftmatrix restore file >/dev/null
expect "restore" 0.1.0
copy
./craftmatrix install --yes >/dev/null
expect "install" 0.1.0
: >deploy/.env
./craftmatrix update >/dev/null
expect "update without a newer release" 0.1.0

cd "$work/origin"
change 0.9.0 v0.9.0
change 0.10.0 v0.10.0
change 0.11.0 v0.11.0-rc.1
cd "$work/copy"
./craftmatrix update >/dev/null
expect "update" 0.10.0
git checkout -q v0.11.0-rc.1
./craftmatrix update >/dev/null
expect "update of a test version" 0.11.0-rc.1
git checkout -q HEAD~3
! ./craftmatrix update >/dev/null 2>&1 || { echo "update between releases did not fail" >&2; exit 1; }

copy
: >deploy/.env
./craftmatrix install >/dev/null
expect "installing again on main" 0.11.0-rc.1
cd "$work/origin"
change 0.11.0
cd "$work/copy"
./craftmatrix update >/dev/null
expect "update on main" 0.11.0-dev.7
echo "The versions are right"
