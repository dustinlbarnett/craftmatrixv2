#!/bin/sh
# Builds the images for the engine tests:
#   localhost/cm-test-stub    the real server image with StubServer as the server
#   localhost/cm-test-proxy   the real proxy image with a Velocity jar inside
#   localhost/cm-test-paper   the real server image with a Paper jar inside (only if PAPER_JAR is set)
# The jars are built in because the test machine may not let containers download.
# Usage: ENGINE=docker VELOCITY_JAR=/path/velocity.jar [PAPER_JAR=...] ./build.sh   (needs a JDK 17+)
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
EOF
"$engine" build -q -t localhost/cm-test-stub "$work"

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
