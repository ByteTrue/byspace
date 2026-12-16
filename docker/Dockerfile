# syntax=docker/dockerfile:1

# BySpace self-hosted edge: one container serving the static web export and
# the E2EE relay on the same origin (one domain, one certificate, one port).
# Both come out of the single `byspace` binary; the daemon is NOT included —
# it runs on your own machine.

ARG NODE_IMAGE=node:22-bookworm-slim
ARG GO_IMAGE=golang:1.27-bookworm

FROM --platform=$BUILDPLATFORM ${NODE_IMAGE} AS web

WORKDIR /tmp/byspace-src

# Manifests first so the `npm ci` layer survives source-only changes (issue 027).
COPY package.json package-lock.json ./
COPY scripts/project-npm.mjs scripts/project-npm.mjs
COPY web/package.json web/
COPY workers/relay/package.json workers/relay/

RUN --mount=type=cache,target=/root/.npm set -eux; \
    node -e 'const fs=require("node:fs"); const pkg=JSON.parse(fs.readFileSync("package.json","utf8")); delete pkg.scripts.prepare; fs.writeFileSync("package.json", `${JSON.stringify(pkg)}\n`);'; \
    node scripts/project-npm.mjs ci

COPY scripts/build-daemon-web-ui.mjs scripts/build-public-docs.mjs scripts/generate-validation-aot.mjs scripts/
COPY web/ web/
COPY public-docs/ public-docs/
COPY CHANGELOG.md ./

ARG BYSPACE_VERSION
RUN set -eux; \
    if [ -n "${BYSPACE_VERSION:-}" ]; then \
      test "$(node -p "require('./package.json').version")" = "${BYSPACE_VERSION}"; \
    fi; \
    node scripts/project-npm.mjs run build:daemon-web-ui; \
    test -f internal/webui/dist/index.html; \
    test -f internal/webui/dist/schemas/byspace.config.v1.json; \
    test -f internal/webui/dist/docs/index.html; \
    test -f internal/webui/dist/changelog.html

FROM --platform=$BUILDPLATFORM ${GO_IMAGE} AS binary

WORKDIR /src

# The local replacement must resolve before download. Keep this layer common
# to both targets and independent of the release version and fork sources.
COPY third_party/go-pty/go.mod third_party/go-pty/go.sum ./third_party/go-pty/
COPY go.mod go.sum ./
RUN go mod download

COPY third_party/go-pty/ ./third_party/go-pty/
COPY internal/ ./internal/
COPY main.go ./
# The web assets are generated, not committed: take them from the npm stage.
COPY --from=web /tmp/byspace-src/internal/webui/dist ./internal/webui/dist
ARG BYSPACE_VERSION
ARG TARGETOS
ARG TARGETARCH
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
      go build -trimpath -ldflags "-s -w -X main.version=${BYSPACE_VERSION}" \
      -o /out/byspace .

FROM --platform=$BUILDPLATFORM debian:12-slim AS trust

# Refresh the root store instead of inheriting whatever the base image shipped.
# Mozilla dropped the eMudhra emSign G3/C1/C3 roots and the Comodo AAA root on
# 2026-10-20, after all eight intermediate CA private keys turned out to be
# generated from a 1-3 bit random value: a runtime holding the pre-2026-10-20
# bundle keeps trusting them, so anything fetched over TLS stays open to
# interception with a forged intermediate. The Go binary dials gh, npm and the
# relay, so it needs the tightened bundle, and the distroless base carries its
# own copy that cannot be apt-get'd into place from here.
RUN set -eux; \
    apt-get update; \
    apt-get install -y --no-install-recommends ca-certificates; \
    rm -rf /var/lib/apt/lists/*

FROM gcr.io/distroless/static-debian12:nonroot
LABEL org.opencontainers.image.source="https://github.com/ByteTrue/byspace"

COPY --from=trust /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=binary /out/byspace /usr/local/bin/byspace

# The web export is embedded in the binary at build time (internal/webui/dist);
# the relay and web UI are stateless, so nothing else goes into the image.
USER nonroot:nonroot

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD ["/usr/local/bin/byspace", "healthcheck", "--url", "http://127.0.0.1:8080"]

CMD ["/usr/local/bin/byspace", "relay", "--addr", "0.0.0.0:8080"]
