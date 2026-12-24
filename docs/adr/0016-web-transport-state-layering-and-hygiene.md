# Share one transport while narrowing Web dependencies

A feature that needs one operation should not have to construct a whole daemon connection. Keep one transport core for connection state, correlation and reconnect. Expose domain clients for Agent controls, Workspace and Git, terminal, Host, schedules and MCP administration. Separate connections per feature would duplicate authentication and make reconnection order observable.

Directory-backed data follows the [checkout identity rule](../architecture.md#right-sidebar-boundary-directory-backed-vs-workspace-owned). A connection generation can invalidate an in-flight result without changing the identity of the directory. Commit the directory replica and its session projection together. Keep persistent replica caching isolated from live state; the Host runtime owns the lifetime of a viewed timeline.

Use callback ports for feature behaviour needed by the runtime. Keep stream parsing out of type declarations and startup storage access out of module imports. Track dependency cycles and unsafe assertions against a measured baseline that can only shrink. Check both relative and aliased imports, and distinguish [wire schemas](0015-protocol-ssot-and-persistence-boundaries.md) from local persistence. Verify reconnect and workspace navigation in desktop and compact browser projects.
