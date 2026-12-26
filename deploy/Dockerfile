# Builds the two images of the control plane: `api` and `caddy`.
# Nothing here is specific to one installation. Settings come from compose.yaml.

FROM node:24-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY docs/install-guide.md /src/docs/
COPY web ./
RUN npm run build

# Debian, because the installer's bundles need GNU tar.
FROM golang:1.26-bookworm AS go
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=0.0.0
# The time zones are for schedules, because the image below has none.
RUN CGO_ENABLED=0 go build -trimpath -tags timetzdata -ldflags "-s -w -X main.version=$VERSION" -o /out/craftmatrix-api ./cmd/api
RUN cmd/agent/installer/build.sh "$VERSION" /out/install

FROM alpine:3.23 AS api
COPY --from=go /out/craftmatrix-api /usr/local/bin/
COPY --from=go /out/install /usr/share/craftmatrix/install
RUN adduser -D -H -u 10001 craftmatrix && install -d -o craftmatrix -g craftmatrix -m 700 /var/lib/craftmatrix
USER craftmatrix
VOLUME /var/lib/craftmatrix
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=5s --start-period=60s --start-interval=1s CMD wget -q -O /dev/null http://127.0.0.1:8080/api/v1/setup
ENTRYPOINT ["/usr/local/bin/craftmatrix-api"]

FROM caddy:2-alpine AS caddy
COPY deploy/Caddyfile /etc/caddy/Caddyfile
COPY --from=web /src/web/dist /srv
