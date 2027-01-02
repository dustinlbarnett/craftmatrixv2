#!/bin/sh
# Builds the images for the engine tests:
#   localhost/cm-test-stub    the real server image with StubServer as the server
#   localhost/cm-test-proxy   the real proxy image with a Velocity jar inside
#   localhost/cm-test-bedrock the real Bedrock image with stubbedrock as the server
#   localhost/cm-test-realbedrock  the real Bedrock image with Mojang's server inside (only if BEDROCK_ZIP is set).
#                             It runs without Minecraft's online services, which a test machine may not reach
#   localhost/cm-test-paper   the real server image with a Paper jar inside (only if PAPER_JAR is set)
#   localhost/cm-test-fabric  the real server image with a Fabric server inside (only if FABRIC_DIR is set).
#                             FABRIC_DIR is a folder where Fabric's server launcher, as fabric.jar, ran once up
#                             to the EULA, with Fabric API and FabricProxy-Lite in mods/
#   localhost/cm-test-neoforge  the real server image with a NeoForge server inside (only if NEOFORGE_DIR is set).
#                             NEOFORGE_DIR is the /data of the server image after it ran with TYPE=NEOFORGE,
#                             VERSION=1.21.11 and SETUP_ONLY=true, with Proxy Compatible Forge in mods/
#   localhost/cm-test-forge   the real server image with a Forge server inside (only if FORGE_DIR is set).
#                             FORGE_DIR is a folder where Forge's installer ran with --installServer
# The jars are built in because the test machine may not let containers download.
# Usage: ENGINE=docker VELOCITY_JAR=/path/velocity.jar [BEDROCK_ZIP=...] [PAPER_JAR=...] [FABRIC_DIR=...] [FORGE_DIR=...] [NEOFORGE_DIR=...] ./build.sh   (needs a JDK 17+)
set -eu
cd "$(dirname "$0")"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
engine=${ENGINE:-docker}

javac --release 17 -d "$work/classes" StubServer.java
jar --create --file "$work/stub.jar" --main-class StubServer -C "$work/classes" .
cat >"$work/start-stub" <<'EOF'
#!/bin/bash
export CUSTOM_SERVER=/server.jar VERSION=${VERSION/LATEST/1.21.11}
exec /image/scripts/start-deployCustom "$@"
EOF
chmod 755 "$work/start-stub"
cat >"$work/Dockerfile" <<'EOF'
FROM docker.io/itzg/minecraft-server:latest
COPY stub.jar /server.jar
COPY start-stub /image/scripts/start-deployPaper
COPY start-stub /image/scripts/start-deployFabric
COPY start-stub /image/scripts/start-deployForge
COPY start-stub /image/scripts/start-deployNeoForge
EOF
"$engine" build -q -t localhost/cm-test-stub "$work"

mkdir -p "$work/bedrock/files"
(cd stubbedrock && GOWORK=off CGO_ENABLED=0 go build -o "$work/bedrock/files/bedrock_server" main.go)
printf 'server-name=Dedicated Server\nserver-port=19132\nmax-players=10\nlevel-name=Bedrock level\nallow-list=true\n' >"$work/bedrock/files/server.properties"
echo '[]' >"$work/bedrock/files/allowlist.json"
echo '[]' >"$work/bedrock/files/permissions.json"
(cd "$work/bedrock/files" && jar --create --no-manifest --file ../bedrock.zip .)
cat >"$work/bedrock/start-stub" <<'EOF'
#!/bin/bash
export VERSION
case $DIRECT_DOWNLOAD_URL in
https://www.minecraft.net/bedrockdedicatedserver/bin-linux/bedrock-server-$VERSION.zip) ;;
*) echo "unexpected address $DIRECT_DOWNLOAD_URL" && exit 1 ;;
esac
export DIRECT_DOWNLOAD_URL=file:///bedrock.zip
exec /opt/bedrock-entry-real.sh "$@"
EOF
chmod 755 "$work/bedrock/start-stub"
cat >"$work/bedrock/Dockerfile" <<'EOF'
FROM docker.io/itzg/minecraft-bedrock-server:latest
COPY bedrock.zip /bedrock.zip
RUN mv /opt/bedrock-entry.sh /opt/bedrock-entry-real.sh && chmod 644 /bedrock.zip
COPY start-stub /opt/bedrock-entry.sh
EOF
"$engine" build -q -t localhost/cm-test-bedrock "$work/bedrock"

if [ -n "${BEDROCK_ZIP:-}" ]; then
  cp "$BEDROCK_ZIP" "$work/bedrock/bedrock.zip"
  sed -i 's/^export VERSION$/export VERSION ONLINE_MODE=false/' "$work/bedrock/start-stub"
  "$engine" build -q -t localhost/cm-test-realbedrock "$work/bedrock"
fi

mkdir "$work/proxy"
cp "$VELOCITY_JAR" "$work/proxy/velocity.jar"
cat >"$work/proxy/Dockerfile" <<'EOF'
FROM docker.io/itzg/mc-proxy:latest
COPY velocity.jar /velocity.jar
RUN sed -i 's#^    getFromPaperMc velocity .*#    BUNGEE_JAR=/velocity.jar#' /usr/bin/run-bungeecord.sh && grep -q 'BUNGEE_JAR=/velocity.jar' /usr/bin/run-bungeecord.sh
ENV SKIP_DOWNLOAD_DEFAULTS=true
EOF
"$engine" build -q -t localhost/cm-test-proxy "$work/proxy"

if [ -n "${PAPER_JAR:-}" ]; then
  mkdir -p "$work/paper/cache"
  cp "$PAPER_JAR" "$work/paper/server.jar"
  # Paper downloads Mojang's server once and patches it. Do that here.
  (cd "$work/paper/cache" && java -Dpaperclip.patchonly=true -jar ../server.jar)
  cat >"$work/paper/start" <<'EOF'
#!/bin/bash
cp -rn /paper-cache/. /data/
export CUSTOM_SERVER=/server.jar VERSION=${VERSION/LATEST/1.21.11}
exec /image/scripts/start-deployCustom "$@"
EOF
  chmod 755 "$work/paper/start"
  cat >"$work/paper/Dockerfile" <<'EOF'
FROM docker.io/itzg/minecraft-server:latest
COPY server.jar /server.jar
COPY cache /paper-cache
COPY start /image/scripts/start-deployPaper
RUN chmod -R a+rX /paper-cache
EOF
  "$engine" build -q -t localhost/cm-test-paper "$work/paper"
fi

if [ -n "${FABRIC_DIR:-}" ]; then
  mkdir "$work/fabric"
  cp -r "$FABRIC_DIR" "$work/fabric/cache"
  # What the first run wrote for itself. The agent has to write these.
  (cd "$work/fabric/cache" && rm -rf config logs eula.txt server.properties)
  cat >"$work/fabric/start" <<'EOF'
#!/bin/bash
cp -rn /fabric-cache/. /data/
export CUSTOM_SERVER=/data/fabric.jar VERSION=${VERSION/LATEST/1.21.11}
exec /image/scripts/start-deployCustom "$@"
EOF
  chmod 755 "$work/fabric/start"
  cat >"$work/fabric/Dockerfile" <<'EOF'
FROM docker.io/itzg/minecraft-server:latest
COPY cache /fabric-cache
COPY start /image/scripts/start-deployFabric
RUN chmod -R a+rX /fabric-cache
EOF
  "$engine" build -q -t localhost/cm-test-fabric "$work/fabric"
fi

if [ -n "${NEOFORGE_DIR:-}" ]; then
  mkdir "$work/neoforge"
  cp -r "$NEOFORGE_DIR" "$work/neoforge/cache"
  (cd "$work/neoforge/cache" && rm -rf config logs eula.txt server.properties)
  # With an exact version that is there already, the image downloads nothing.
  cat >"$work/neoforge/start" <<'EOF'
#!/bin/bash
cp -rn /neoforge-cache/. /data/
export VERSION=1.21.11 NEOFORGE_VERSION=$(jq -r .forgeVersion /data/.neoforge-manifest.json)
exec /image/scripts/start-deployNeoForge-real "$@"
EOF
  chmod 755 "$work/neoforge/start"
  cat >"$work/neoforge/Dockerfile" <<'EOF'
FROM docker.io/itzg/minecraft-server:latest
RUN mv /image/scripts/start-deployNeoForge /image/scripts/start-deployNeoForge-real
COPY cache /neoforge-cache
COPY start /image/scripts/start-deployNeoForge
RUN chmod -R a+rX /neoforge-cache
EOF
  "$engine" build -q -t localhost/cm-test-neoforge "$work/neoforge"
fi

if [ -n "${FORGE_DIR:-}" ]; then
  mkdir "$work/forge"
  cp -r "$FORGE_DIR" "$work/forge/server"
  cat >"$work/forge/start" <<'EOF'
#!/bin/bash
cp -rn /forge-server/. /data/
CUSTOM_SERVER=$(ls /data/forge-*-shim.jar)
export CUSTOM_SERVER VERSION=${VERSION/LATEST/1.21.11}
exec /image/scripts/start-deployCustom "$@"
EOF
  chmod 755 "$work/forge/start"
  cat >"$work/forge/Dockerfile" <<'EOF'
FROM docker.io/itzg/minecraft-server:latest
COPY server /forge-server
COPY start /image/scripts/start-deployForge
RUN chmod -R a+rX /forge-server
EOF
  "$engine" build -q -t localhost/cm-test-forge "$work/forge"
fi
