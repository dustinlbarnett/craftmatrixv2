#!/bin/sh
# Builds craftmatrix-lobby.jar, the plugin for lobby servers. The result is in
# the repository, because the API contains it and should build without Java.
# Run this after every change in src/. Needs curl, sha256sum and Java 21.
# ../protect/build.sh builds the plugin in protect/ with it.
set -eu
name=${1:-lobby} test=${2:-LobbyTest}
cd "$(dirname "$0")/../$name"

# The oldest Paper that the plugin runs on. Its jar contains the API.
paper=234a9b32098100c6fc116664d64e36ccdb58b5b649af0f80bcccb08b0255eaea
url=https://fill-data.papermc.io/v1/objects/$paper/paper-1.20.1-196.jar

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl -fsSL -o "$work/paper.jar" "$url"
echo "$paper  $work/paper.jar" | sha256sum -c --quiet
(cd "$work" && java -Dpaperclip.patchonly=true -jar paper.jar)

mkdir "$work/classes"
find "$work/libraries" -name '*.jar' | sort | tr '\n' ':' > "$work/path"
find src test -name '*.java' | LC_ALL=C sort > "$work/files"
grep '^src/' "$work/files" > "$work/sources"
javac --release 17 -proc:none -Xlint:all,-classfile -g:source,lines -cp "$(cat "$work/path")" -d "$work/classes" @"$work/sources"

mkdir "$work/tests"
javac --release 17 -proc:none -cp "$work/classes:$(cat "$work/path")" -d "$work/tests" $(grep '^test/' "$work/files")
java -ea -cp "$work/tests:$work/classes:$(cat "$work/path")" "craftmatrix.$name.$test"

version=$(cat VERSION)
sed "s/@VERSION@/$version/" src/plugin.yml > "$work/classes/plugin.yml"
cp ../LICENSE "$work/classes/"
[ ! -f src/config.yml ] || cp src/config.yml "$work/classes/"
# The source goes along, as the license asks for. It also lets a Go test notice
# that the jar is older than the source.
cp -r src "$work/classes/src"
# With a fixed time and order, and without compression, the same source always gives the same file.
(cd "$work/classes" && find . -type f | sed 's|^\./||' | LC_ALL=C sort > ../list)
(cd "$work/classes" && jar --create --no-compress --no-manifest --date=2026-01-01T00:00:00Z --file "$work/out.jar" @../list)
mv "$work/out.jar" "craftmatrix-$name.jar"
chmod 644 "craftmatrix-$name.jar"
echo "Built craftmatrix-$name.jar $version"
