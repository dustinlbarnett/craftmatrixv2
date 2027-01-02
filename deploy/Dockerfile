# Builds the two images of the control plane: `api` and `caddy`.
# Nothing here is specific to one installation. Settings come from compose.yaml.
# All programs run on the processor of the building machine, so the pipeline can
# build for another one without emulating it.

FROM --platform=$BUILDPLATFORM node:24-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY docs/install-guide.md docs/whats-new.md /src/docs/
COPY licenses /src/licenses/
COPY LICENSE /src/
COPY web ./
RUN npm run build

# Debian, because the installer's bundles need GNU tar.
FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS go
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=0.0.0
RUN cmd/agent/installer/build.sh "$VERSION" /out/install
RUN install -d -m 700 /out/data/craftmatrix
ARG TARGETARCH
# The time zones are for schedules, because the image below has none.
RUN CGO_ENABLED=0 GOARCH=$TARGETARCH go build -trimpath -tags timetzdata -ldflags "-s -w -X main.version=$VERSION" -o /out/craftmatrix-api ./cmd/api

FROM alpine:3.23 AS api
COPY --from=go /out/craftmatrix-api /usr/local/bin/
COPY --from=go /out/install /usr/share/craftmatrix/install
COPY LICENSE licenses/*.txt /usr/share/licenses/craftmatrix/
COPY --from=go --chown=10001:10001 /out/data/ /var/lib/
# Installations compare their version with this one to tell when there is an update.
ARG VERSION=0.0.0
LABEL org.opencontainers.image.title=CraftMatrix org.opencontainers.image.licenses=AGPL-3.0-only org.opencontainers.image.source=https://github.com/dustinlbarnett/craftmatrixv2 org.opencontainers.image.version=$VERSION
USER 10001:10001
VOLUME /var/lib/craftmatrix
EXPOSE 8080 51821/udp
# --start-interval would need Docker 25 or newer.
HEALTHCHECK --interval=5s --timeout=5s --start-period=5m CMD wget -q -O /dev/null http://127.0.0.1:8080/api/v1/setup
ENTRYPOINT ["/usr/local/bin/craftmatrix-api"]

FROM caddy:2-alpine AS caddy
COPY deploy/Caddyfile /etc/caddy/Caddyfile
COPY --from=web /src/web/dist /srv
LABEL org.opencontainers.image.title=CraftMatrix org.opencontainers.image.licenses=AGPL-3.0-only org.opencontainers.image.source=https://github.com/dustinlbarnett/craftmatrixv2
