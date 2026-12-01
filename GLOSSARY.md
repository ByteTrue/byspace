# BySpace

BySpace is an agent-first development environment for running, monitoring, and interacting with local AI coding agents across projects and hosts.

## Language

**Host**:
A machine running a BySpace daemon that owns local filesystems, Git checkouts, and **Agent session** processes.
_Avoid_: Connection, server

**Project**:
A tracked root directory (either a Git repository or a plain directory) registered on one or more **Hosts**.
_Avoid_: Repo, repository

**Branch**:
A Git branch checked out in a **Project**'s main directory or in a **Worktree**.

**Worktree**:
An isolated Git working tree created for a **Project** so a separate **Branch** can be worked on in parallel without disturbing the main checkout.
_Avoid_: Checkout

**Workspace**:
The single active working environment for one **Branch** of a Git **Project** (or the single directory of a non-Git **Project**) on one **Host**, containing **Agent sessions** and terminals. Named directly by its **Branch** (or directory for non-Git **Projects**), with no separate workspace title.
_Avoid_: Folder, directory, session, checkout

**Agent session**:
A single conversation with an AI coding agent running inside a **Workspace**, displayed as a tab. Owns the task-level title rather than the enclosing **Workspace**.
_Avoid_: Task, job, run
