# BySpace

这里补充重建时需要区分的产品概念。已有术语沿用 [Paseo 术语表](docs/glossary.md)。

## Language

**Web 客户端**：
用户在浏览器中连接 Daemon、操作工作区和查看 Agent 会话的应用。
_Avoid_：官网、文档站

**公共 Web 入口**：
发行方提供的 **Web 客户端**访问地址，供用户直接打开应用或在浏览器中打开配对链接。打开此入口本身不授予任何 Daemon 的访问权。
_Avoid_：公开主机、Daemon 地址

**Relay**：
客户端与 Daemon 之间可选的加密通信中继。使用中继无需将 Daemon 加入 **Paseo Hub**。
_Avoid_：Hub、自动化服务

**默认 Relay**：
发行方提供的 **Relay**，用户启用中继且未指定自定义地址时使用。默认地址与是否启用中继是两个独立的选择。
_Avoid_：默认开启中继

**配对**：
在一台设备上建立并保存到目标 Daemon 的连接。配对可以使用**一次性邀请**，普通配对信息本身不等于邀请。

**一次性邀请**：
由具备相应权限的用户签发、供设备兑换指定账号访问权的凭据。它可以与连接信息一同交给接收方。
_Avoid_：普通配对码、主机密码

**已保存的登录**：
Daemon 为特定设备与账号保留的登录关系，允许该设备在授权仍然有效时再次连接。客户端记住主机密码也能让用户免于重复输入，但两者的撤销方式不同。
_Avoid_：已保存的主机、已保存的密码、永久授权

**Paseo Hub**：
组织通过外部事件或计划在已授权的 Daemon 上触发 Agent 工作的自动化产品。托管版和自托管版都属于 **Paseo Hub**。
_Avoid_：Relay、Daemon 本地计划

**隧道提供方（Tunnel provider）**：
为用户选定的服务提供外部访问地址的工具，例如 Cloudflare Tunnel 和 Tailscale Funnel。工作区脚本和 MCP 服务都可以使用隧道。
_Avoid_：Relay

**Paseo 插件**：
为 Paseo 客户端或 Daemon 扩展功能的组件。上游随产品交付的称为内置插件，用户也可以安装第三方插件。
_Avoid_：Agent Provider、外部工具

**受控内置集成**：
由 BySpace 随版本确定、限定用途和权限的正式产品能力，例如内置的**用量来源**和**隧道提供方**。用户在相应功能中配置和授权，不能自行向 BySpace 安装或加载集成代码。
_Avoid_：第三方插件、插件市场、外部命令

**Agent Provider**：
负责将 Agent 会话交给特定编码工具运行的集成。用户可以为同一个提供方配置多个 Provider instance。
_Avoid_：Paseo 插件、模型

**用量来源（Usage source）**：
提供账户或订阅用量信息的集成。一个来源可以对应多个 **Agent Provider**，也可以独立存在。
_Avoid_：Agent Provider
