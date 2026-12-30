# 用一个 Go 主程序分发核心能力

各桌面平台分发一个 Go 主程序，统一提供 CLI、Daemon、Relay 和桌面入口，Docker 包装适合无图形环境的同源构建。为保留终端跨 Daemon 重启存活等行为，允许主程序承担必要的独立进程角色，并按需释放必要的平台辅助文件。核心运行无需 Node、Bun 或独立 Web 服务，[受控内置集成的可选宿主](0012-on-demand-bun-host.md)由 Go 按需管理。

主程序内嵌 Web 客户端，保留显式设置及其优先级。普通 Daemon 默认关闭 Web UI，Docker 默认开启，桌面启动无需对外开放 Web UI。提供页面与[授权访问 Daemon](0011-client-authorization.md) 是两个独立决定。
