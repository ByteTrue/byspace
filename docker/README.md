# Self-hosted BySpace container

The published container is one image, `ghcr.io/bytetrue/byspace`, that serves
the static web UI and the relay from the same port. The daemon is **not**
included — it runs on your own machine.

```bash
docker compose up -d          # web + relay, HTTP on :8080
```

For TLS (one domain covers both the web UI and the relay WebSocket), see the
`tls` profile in [docs/docker.md](../docs/docker.md). That doc also covers
version pinning, connecting your daemon, and the plain-HTTP tradeoffs.

Want the daemon in a container instead? Copy the `byspace` binary into your own image with the agent CLIs you use:

```Dockerfile
FROM ghcr.io/bytetrue/byspace:latest AS byspace
FROM node:22
COPY --from=byspace /usr/local/bin/byspace /usr/local/bin/byspace
RUN npm install -g @anthropic-ai/claude-code @openai/codex opencode-ai
EXPOSE 6777
CMD ["byspace", "serve", "--addr", "0.0.0.0:6777"]
```

The image is built by [.github/workflows/docker.yml](../.github/workflows/docker.yml),
multi-arch (amd64/arm64), published on release tags.
