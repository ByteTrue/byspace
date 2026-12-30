#!/bin/sh
# Package only the binary, trust roots, notices and empty home. Never send the
# repository, developer home or build environment to the Docker daemon.
set -eu
cd "$(dirname "$0")/.."
arch=${GOARCH:-$(go env GOARCH)}
case "$arch" in
  amd64|arm64) ;;
  *) echo "Expected GOARCH=amd64 or arm64" >&2; exit 1 ;;
esac
if ! grep -q __BYSPACE_HINT_JSON__ internal/web/bundle/dist/index.html; then
  echo "Prepare the embedded Expo client with go generate ./internal/web first" >&2
  exit 1
fi
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
mkdir -m 700 "$stage/home"
mkdir "$stage/notices"
cp LICENSE third_party/*.LICENSE third_party/*.NOTICE "$stage/notices/"
cat /usr/share/ca-certificates/mozilla/*.crt > "$stage/ca-certificates.crt"
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags="-s -w" -o "$stage/byspace" ./cmd/byspace
docker build --network=none --platform "linux/$arch" -f docker/base/Dockerfile -t "${BYSPACE_IMAGE:-byspace:local}" "$stage"
