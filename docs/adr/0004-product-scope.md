# 以正式客户端和对外接口界定重建范围

重建以导入的 Paseo 上游提交 `05ee512c080d3a2925c930a97e8bad7a2531d7bc` 为行为基线。除已明确的产品差异外，以该版本的源码、协议、测试及可观察行为核对各端条件界面、状态转换和异常语义。

重建覆盖 Web、iOS、Android、Wails 桌面、CLI、Daemon、Relay、Docker，以及用户通过客户端 SDK 和 MCP 使用主体功能的完整路径。保留实验性 GPUI 客户端、官网和独立工作流库的上游源码，本阶段不为这些独立项目重建发行体系。涉及 [Hub](0005-exclude-hub.md) 和 [插件](0006-native-integrations.md) 的路径按各自的边界处理。

## 平台与验收

Windows 是首要开发和体验平台。桌面支持 Windows x64 和 arm64、Apple Silicon macOS（arm64）及 Linux x64。Intel Mac 不在支持、发行或验收范围内。

为控制日常开销，按变更在本地或隔离环境做必要测试和实际界面验证，不为每个小改动重复运行全量 CI。其他平台的整体验收不阻塞 Windows 主线开发。最终阶段必须运行完整跨平台 CI，所有支持目标都要完成整体验收，原生交互仍需实测。
