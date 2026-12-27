# Resolve each Provider once and publish its capabilities

A Provider override can change the command or the model without changing the underlying protocol. Branching on the selected ID loses inherited behaviour, while branching on protocol alone loses the user's selection. Keep those facts distinct throughout launch, catalog discovery, idle cleanup, switching and history recovery.

- One registry contains the default built-ins and opt-in native Providers. Resolve the full override chain to an immutable selection, including the command and environment, without rewriting the input configuration. Reject cycles and unknown bases. Apply defaults only at the boundary that owns them; a missing required ID inside the daemon is an error.
- Each protocol owns a driver for launch, catalog probes, history, native archive, option validation, model identity and image encoding. ACP aliases inherit the adapter of their base preset. This keeps protocol quirks out of callers, including automatic naming.
- The daemon combines static declarations and runtime observations into **Provider capabilities**. It owns modes and defaults, rewind, tool policy, catalog scope, Chief eligibility, stop probes, question dismissal and restart scope. The Web app owns presentation. An installed driver alone cannot prove an operation is available in a live session.

Keep [#348](https://github.com/ByteTrue/byspace/pull/348)'s explicit selections, resumable history segments, switch failure recovery and Chief tool restrictions. A second Web manifest of behavioural defaults would let the picker drift from the launch result. See [Providers](../providers.md) and [Provider overrides](../custom-providers.md).
