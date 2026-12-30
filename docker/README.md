# BySpace headless image

Build from the repository root on a Linux host with Go (see go.mod), Node 22,
npm, the Debian or Ubuntu ca-certificates package, and Docker with Compose v2.
Use a clean checkout with the workspace dependencies installed. Node is needed
only on the build host to export Expo. Regenerate after frontend changes.

```sh
EXPO_OFFLINE=1 EXPO_NO_TELEMETRY=1 go generate ./internal/web
docker/build.sh
node docker/smoke.mjs
```

The build script stages the static Go executable with its embedded Expo assets,
license notices and public Mozilla trust roots. The Docker build runs offline.
The smoke test uses a fresh Compose project, a random loopback port and a
temporary named volume. It removes that project's resources when finished.

By default the image is tagged `byspace:local` for the build host architecture.
Set `GOARCH=arm64 BYSPACE_IMAGE=byspace:arm64` when cross-building from amd64.
Run the smoke test on a matching Linux host with the same `BYSPACE_IMAGE`.
The manual Docker verification workflow runs both architectures natively and
does not publish images.

See the [Docker guide](../public-docs/server/docker.md) for first login,
persistent storage and foreground settings.
