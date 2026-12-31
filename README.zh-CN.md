# BySpace

[English](README.md) · [日本語](README.ja.md) · [한국어](README.ko.md)

通过 Expo 客户端管理自己设备上的编程 Agent、工作区和终端。同一个 Go 主程序提供 CLI、Daemon 和可选的 Relay，桌面构建还包含 Wails。运行内嵌 Web 客户端无需另开 Web 服务，也无需 Node 或 Bun。各 Agent 工具可能有自己的运行环境要求。

## 从源码构建

在仓库根目录操作，准备 Go 1.26 或更高版本、Node 24 和 npm。Windows 桌面需要 WebView2 Runtime。在 PowerShell 中执行以下命令。

```powershell
$env:LEFTHOOK = "0"
$env:ELECTRON_SKIP_BINARY_DOWNLOAD = "1"
$env:ONNXRUNTIME_NODE_INSTALL = "skip"
npm ci --no-audit --no-fund
npm run build:desktop
npm run dev:win:desktop
```

构建会导出 Web 与桌面客户端，生成 `build/byspace.exe`。Wails 通过本机私有 IPC 连接。切换到前台 Web 开发或重新构建前，先退出桌面应用。

Apple Silicon macOS 需安装 Xcode 命令行工具。Linux x86-64 桌面需要 C 编译器和 GTK 4、WebKitGTK 6、XScreenSaver 开发包。在 Shell 中导出上面的环境变量，执行相同的 npm 安装与构建命令，再用 `npm run dev:desktop` 启动。无桌面的 Linux 安装依赖后可用 `npm run build:headless` 构建。产物为 `build/byspace`。

## 体验内嵌 Web 与首次授权

1. 构建完成后运行 `npm run dev`，Windows 也可用 `npm run dev:win`。保持前台运行，在本机打开 [localhost:6868](http://localhost:6868)。
2. 在仓库根目录另开一个私密终端，执行 `npm run --silent cli -- --json access invite --add-device owner`。
3. 在浏览器选择直接连接（Direct connection）和 URI，粘贴完整的 `links.local` 值后连接。请勿分享该一次性邀请。同一浏览器刷新后会复用有效的设备授权。
4. 用 `npm run cli -- daemon status` 查看状态。用 `npm run cli -- daemon stop` 停止前台进程。

开发命令共用 `.dev/byspace-home`，初始监听地址为 `127.0.0.1:6868`。Web 开发会显式开启界面并关闭 Relay。直接给主程序传入 `--help` 可查看常规用法。普通新安装使用 `~/.byspace` 和端口 6867，默认关闭 Web 与 Relay。请勿指向原版安装目录。容器用法见 [Docker 指南](public-docs/server/docker.md)。

只改 Go 代码时，可用 `npm run build:wails`（桌面）或 `npm run build:go`（无桌面）复用已有前端资源。修改 Expo 后请重新完整构建。构建后可运行 `npm run test:entry` 验证入口。详见 [Windows x64 本地评估包与许可核对](public-docs/installation.zh-CN.md)。

## 归属与许可

本项目基于 Mohamed Boudra 与贡献者开发的 [PASEO](https://github.com/getpaseo/paseo)。参见 [Apache-2.0 许可](LICENSE) 和 [第三方声明](third_party/)。
