---
title: Docker
description: 在本机 Docker 主机上运行 BySpace 和内置 Web 客户端。
nav: Docker
order: 61
category: Server
---

# Docker

先[构建本地镜像](../../docker/README.md)。镜像以 UID 和 GID 10001 在前台运行 BySpace 守护进程，内置 Web 客户端。全新安装默认启用 Web，关闭中继。

```sh
docker run --pull=never -d --name byspace \
  -p 127.0.0.1:6867:6867 \
  -v byspace-home:/home/byspace \
  byspace:local
```

也可以在仓库根目录运行 Compose 示例。两种方法任选一种，避免端口冲突。Compose 项目会管理自己的命名卷。

```sh
docker compose -f docker/docker-compose.example.yml up -d --wait
```

## 首次登录 {#first-login}

在 Docker 主机上打开 http://localhost:6867。能访问这个端口的客户端都可以打开页面，但要控制守护进程，即使在本机也需要授权。请在主机的私人终端中为自己的浏览器生成一次性邀请。

```sh
docker exec byspace byspace access invite --add-device owner
```

使用 Compose 时，将本文命令中的 `docker exec byspace` 替换为 `docker compose -f docker/docker-compose.example.yml exec byspace`。

选择**直接连接**和 URI 选项，输入 `tcp://localhost:6867?invite=TOKEN`，将 TOKEN 换成返回的令牌。请妥善保管令牌。下次访问时，浏览器会复用有效的设备授权。在容器内运行 `byspace access ls` 查看设备，运行 `byspace access revoke DEVICE_ID` 撤销授权。

## 健康检查和设置 {#health-and-settings}

```sh
docker ps --filter name=byspace
docker logs byspace
docker exec byspace byspace daemon status
docker exec byspace byspace daemon config get
```

Docker 通过私有 IPC 检查本机守护进程。在主机上访问 `http://localhost:6867/api/health` 还能检查发布的 HTTP 端口。status 显示当前生效的设置，config 显示已保存的设置。

- 镜像在容器内设置 `BYSPACE_LISTEN=0.0.0.0:6867`。同一网络中的其他容器可能访问该端口，请使用可信的私有网络。
- 示例只绑定主机回环地址。使用 Compose 时，可通过 `BYSPACE_HOST_PORT` 更改主机端口。浏览器和邀请 URI 应使用相同的主机端口。发布端口不会授予访问权限。
- 要持续关闭 Web，请运行以下命令。即使页面返回 404，健康检查和本机管理仍然可用。

```sh
docker exec byspace byspace daemon config set features.webUi.enabled false
docker restart byspace
```

使用 Compose 时，运行 `docker compose -f docker/docker-compose.example.yml restart byspace`。要重新启用 Web，保存 `true` 并重启。如只需在本次部署中关闭 Web，请在 docker run 的镜像名前加上 `-e BYSPACE_WEB_UI_ENABLED=false`，或在 Compose 中设置相应环境变量。部署变量优先于保存的值，原有配置会保留。移除变量并重建容器即可恢复原设置。

## 存储和工具 {#storage-and-tools}

备份或替换容器前，请正常停止容器。复用原卷可保留守护进程身份、授权和配置。请保护整个卷的隐私，切勿挂载已有的 Paseo 安装目录。如果卷不可读或使用了更新且不兼容的数据格式，请检查错误，使用兼容版本或已验证的备份，并保留原始数据。

基础镜像不包含 Shell、Node、Bun 或 Agent CLI。需要 Git、Shell、提供商 CLI 或其他运行时的工具需另行准备兼容镜像。只挂载明确要共享的项目目录，避免将凭据和无关的主机文件带入容器。
