---
title: BySpace 安装说明
description: 在本地构建和核对 Windows x64 便携评估包。
nav: 安装
order: 2
---

# Windows 版 BySpace {#installation}

当前构建尚无已核实的公开安装包或更新渠道。源码见 [BySpace 仓库](https://github.com/ByteTrue/byspace)。上游 PASEO 安装器、应用商店条目和 npm CLI 属于另一个产品。

## 使用本地评估包 {#using-a-local-evaluation-copy}

运行环境为 Windows x64 和 Microsoft Edge WebView2 运行时。请完整保留 `BySpace-windows-x64-local` 文件夹，其中只有一个程序 `byspace.exe`，另附 `LICENSE`、`THIRD-PARTY.txt`、`manifest.json` 和两份说明。打开前请将下面命令得到的 SHA256 与构建方另行提供的摘要对照。包内清单可检查文件是否一致，无法自行证明来源。

```powershell
Get-FileHash .\byspace.exe -Algorithm SHA256
```

双击 `byspace.exe` 打开桌面应用。运行时无需安装 Node.js 或 Electron。Windows x64 本地评估版内置语音识别和合成运行库。使用听写前，请在语音设置中下载并选中识别模型。使用语音对话时，还需分别为听取和朗读选中已安装的模型。评估版未经签名，没有安装器，也未验证升级。请与已有安装分开放置。便携程序仍可能将用户数据写到程序目录之外。

## 从源码构建 {#building-from-source}

使用目标提交的干净工作树，准备 Go 1.26 或更新版本、Node.js 24 和 npm。在 x64 Visual Studio 开发者 PowerShell 中确认 Windows SDK 的 `rc.exe` 和 MSVC 的 `cvtres.exe` 可用。按照仓库 README 安装锁定依赖，通过 `npm run build:desktop` 导出两个客户端。依赖已缓存后，在仓库根目录运行以下命令。

```powershell
npm run build:windows:portable
```

只使用命令最后打印的 EXE 所在的评估包目录。上级目录包含中间构建文件。在构建机上可用下面的命令核验包结构和摘要，请将示例路径替换为实际目录。

```powershell
node scripts/windows-notices.mjs "build/portable-XXXXXX/BySpace-windows-x64-local"
```

文件夹名称仅标识本地样本。请查看清单中的提交、工作树修改标志与许可复核项。在完成许可核对前，请勿对外分发。
