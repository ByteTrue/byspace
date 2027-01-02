---
title: BySpace 本机 Worktree
description: BySpace 本地工作树的目录位置、分支选择和文件管理说明。
nav: BySpace 本机 Worktree
order: 11
category: Features
---

# BySpace 本机 Worktree {#local-worktrees}

在新建 Workspace 的隔离选项中选择项目目录、新建 Worktree 或已有 Worktree。新建时可以从指定引用分支，也能直接检出已有分支。短名称作为起点时优先使用本机已有的远端跟踪引用。需要本地提交时请明确写出 `refs/heads/<分支名>`。这里不会自动联网获取远端更新，也不会执行 Git 钩子或仓库指定的外部过滤器。

默认目录为 `$BYSPACE_HOME/worktrees`，按来源目录分组。可用本机 `byspace daemon config set worktrees.root <绝对路径>` 指定根目录。请选用独立、无符号链接的本地目录。

## 授权复制普通文件 {#copy-files}

BySpace 不加载上游复制插件。只有本机 Owner 在安装配置中逐项授权可信来源和普通文件，且 Owner 以具备工作区读、写及管理权限的连接创建新 Worktree 时，内置复制才会生效。项目中的 `.worktreeinclude` 只能缩小复制范围。不要授权凭据、密钥或含敏感信息的文件。

例如，本机 Git 根目录为 `/home/me/demo`，以下命令允许复制一个无敏感内容的样例文件。命令会替换整个授权表，多项授权请一起填写。Windows 上请将 JSON 键换成与 Git 根目录对应的绝对路径，如 `"C:\\projects\\demo"`，文件名仍用正斜杠。

```sh
byspace daemon config set worktrees.copyFiles '{"/home/me/demo":["config/example.sample"]}'
```

源目录的 `.worktreeinclude` 可使用 Git 忽略规则，例如一行 `config/*.sample` 加一行 `!config/skip.sample`。只有在源和目标都被 Git 忽略且未跟踪的普通文件才符合条件。已有目标保持原样，路径不安全或复制失败会中止创建。复用、恢复不重新复制。撤销全部复制授权请在本机运行 `byspace daemon config unset worktrees.copyFiles`。撤销不删除先前已复制的文件。

归档最后一个活跃引用时，BySpace 只移除在自己的数据库和 Git 管理目录中都能核实归属的 Worktree。确认丢弃未提交改动前请另行保留需要的文件。恢复可以重建检出目录，不能找回已丢弃的未提交改动。
