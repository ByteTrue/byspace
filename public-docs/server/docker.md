---
title: Docker
description: Run BySpace and its embedded Web client on a local Docker host.
nav: Docker
order: 61
category: Server
---

# Docker

[Build the local image](../../docker/README.md) first. The image runs the
BySpace Daemon in the foreground as UID and GID 10001. It includes the Web
client. A fresh installation starts with Web enabled and Relay disabled.

```sh
docker run --pull=never -d --name byspace \
  -p 127.0.0.1:6867:6867 \
  -v byspace-home:/home/byspace \
  byspace:local
```

Alternatively, from the repository root, run the Compose example. Choose one
method so that only one container uses the port. The Compose project manages
its own named volume.

```sh
docker compose -f docker/docker-compose.example.yml up -d --wait
```

## First login

Open http://localhost:6867 on the Docker host. The page is public to clients
that can reach this port. Control requires authorization even on localhost.
In a private terminal on the host, issue a one-time invitation for your own
browser.

```sh
docker exec byspace byspace access invite --add-device owner
```

For Compose, replace `docker exec byspace` in this guide with
`docker compose -f docker/docker-compose.example.yml exec byspace`.

Select **Direct connection** and the URI option. Enter
`tcp://localhost:6867?invite=TOKEN` with the returned token. Keep the token
private. On later visits the browser reuses its valid device authorization.
Use `byspace access ls` inside the container to review devices and
`byspace access revoke DEVICE_ID` to revoke a device.

## Health and settings

```sh
docker ps --filter name=byspace
docker logs byspace
docker exec byspace byspace daemon status
docker exec byspace byspace daemon config get
```

Docker checks the local Daemon worker through private IPC. On the host,
`http://localhost:6867/api/health` also checks the published HTTP path.
The status command reports active settings. The config command reports saved
settings.

- The image sets `BYSPACE_LISTEN=0.0.0.0:6867` inside the container. Other
  containers on the same network may reach it. Use a trusted private network.
- The example publishes only to host loopback. With Compose, set
  `BYSPACE_HOST_PORT` to change the host port. Use the same host port in the
  browser and invitation URI. Publishing a port never grants access.
- To disable Web persistently, run the commands below. Health and local
  management remain available when the page returns 404.

```sh
docker exec byspace byspace daemon config set features.webUi.enabled false
docker restart byspace
```

With Compose use `docker compose -f docker/docker-compose.example.yml restart byspace`.
To enable Web again, save `true` and restart. For a single deployment, add
`-e BYSPACE_WEB_UI_ENABLED=false` to Docker run before the image name or set
the equivalent Compose environment entry. Explicit deployment variables override
saved values without rewriting them. Remove the override and recreate the
container to restore the saved setting.

## Storage and tools

Stop the container normally before backing up or replacing it. Reuse the same
volume to retain the Daemon identity, authorizations and configuration. Keep the
entire volume private. Never mount an existing Paseo installation. If a volume
is unreadable or has a newer incompatible schema, inspect the error and use a
compatible version or a known-good backup. Keep the original data intact.

The base image contains no shell, Node, Bun or agent CLIs. Tools requiring Git,
a shell, a provider CLI or another runtime need a separately prepared compatible
image. Only mount project directories you explicitly intend to share. Keep
credentials and unrelated host files out of the container.
