---
title: Local worktrees in BySpace
description: Choose a Git branch, configure where BySpace stores local worktrees, and control which files it copies.
nav: Local worktrees in BySpace
order: 11
category: Features
---

# Local worktrees in BySpace {#local-worktrees}

When creating a workspace, choose the project directory, a new worktree, or an existing worktree. A new worktree can check out an existing branch or start a branch from a reference. For a short starting reference, BySpace prefers a locally available remote-tracking ref. Use `refs/heads/<branch>` to start from the local branch. BySpace skips network fetches, Git hooks, and external filters configured by the repository.

BySpace groups worktrees by source directory under `$BYSPACE_HOME/worktrees`. Run `byspace daemon config set worktrees.root <absolute-path>` locally to choose a dedicated local directory without symbolic links.

## Allow file copying {#copy-files}

BySpace uses a built-in copier. The local owner must authorize each trusted source and regular file in the installation settings. The owner must also create the new worktree through a connection with workspace read, write, and management permissions. A project’s `.worktreeinclude` can only narrow this list. Keep credentials, keys, and sensitive files out of it.

For example, to allow a sample file from a repository rooted at `/home/me/demo`, run the following command. It replaces the entire list, so include all entries together. On Windows, use an absolute Git root such as `"C:\\projects\\demo"` for the JSON key and forward slashes for the relative file name.

```sh
byspace daemon config set worktrees.copyFiles '{"/home/me/demo":["config/example.sample"]}'
```

In the source directory’s `.worktreeinclude`, use Git ignore patterns such as `config/*.sample` followed by `!config/skip.sample` on a separate line. Files must be regular, untracked, and ignored by Git in both directories. Existing destinations remain intact. Unsafe paths or copy failures stop creation. Reusing or restoring a worktree skips copying. Run `byspace daemon config unset worktrees.copyFiles` locally to revoke all permissions. Files already copied remain in place.

When you archive the last active reference to a worktree, BySpace removes it only if both its database and Git’s administrative directory confirm ownership. Save any changes you need before confirming that BySpace can discard them. Restoring the checkout cannot recover discarded changes.
