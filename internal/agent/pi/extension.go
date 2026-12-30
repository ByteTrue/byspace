package pi

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// Marker prefixes the pi integration extension emits through `ctx.ui.notify`. They are the only
// channel an extension has for reporting data back to the host, so the daemon parses them out of
// the notification stream.
const (
	EntryCaptureMarker       = "BYSPACE_ENTRY_CAPTURE"
	SubmittedUserEntryMarker = "BYSPACE_SUBMITTED_USER_ENTRY"
	ProviderTurnStartMarker  = "BYSPACE_PROVIDER_TURN_STARTED"
	CommandResultMarker      = "BYSPACE_COMMAND_RESULT"

	// TreeExtensionCommand is the slash command whose payload asks pi to navigate its
	// conversation tree — the mechanism rewind is built on, since pi exposes no RPC for it.
	TreeExtensionCommand = "byspace_tree"
	// CaptureExtensionCommand asks the extension to emit the current entry list.
	CaptureExtensionCommand = "byspace_capture"
)

// piIntegrationExtension is the pi extension source generated per agent.
//
// Ported from createPiBySpaceExtensionFile in archive/.../providers/pi/agent.ts. It exists
// because pi exposes two things only through extensions: entry capture (which user message
// carries which tree entry id) and tree navigation (rewind). Without it, `agent.rewind` cannot
// work at all — the Go daemon previously faked it by truncating its in-memory timeline, which
// changes nothing in the provider and is lost on the next hydration.
const piIntegrationExtension = `
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import { dirname } from "node:path";

function decodePayload(encoded) {
  return JSON.parse(Buffer.from(encoded, "base64url").toString("utf8"));
}

function readTextContent(content) {
  if (typeof content === "string") {
    return content;
  }
  if (!Array.isArray(content)) {
    return "";
  }
  return content
    .filter((part) => part && part.type === "text" && typeof part.text === "string")
    .map((part) => part.text)
    .join("\n\n");
}

function getCapturedUserEntries(ctx) {
  return ctx.sessionManager
    .getEntries()
    .filter((entry) => entry.type === "message" && entry.message?.role === "user")
    .map(toCapturedUserEntry);
}

function toCapturedUserEntry(entry) {
  return {
    id: entry.id,
    parentId: entry.parentId ?? null,
    text: readTextContent(entry.message.content),
  };
}

function checkpointForPrompt(prompt) {
  const match = prompt.match(/\n\n(<byspace-system>\n\[BySpace archived Chief checkpoint context\.[^\n]*\nBYSPACE_CHECKPOINT_REQUEST_TOKEN:([^\s]+)\n[\s\S]*\n<\/byspace-system>)$/);
  if (!match) return;
  return {
    suffix: match[0],
    context: match[1].replace("\nBYSPACE_CHECKPOINT_REQUEST_TOKEN:" + match[2], ""),
    token: match[2],
  };
}

function stripCheckpoint(message, suffix) {
  // Pi may append image normalization hints after the original prompt.
  const strip = text => text.replace(suffix, "");
  if (typeof message.content === "string") return { ...message, content: strip(message.content) };
  const content = message.content.map(part => part.type === "text" ? { ...part, text: strip(part.text) } : part);
  return { ...message, content };
}

function emitEntryCapture(ctx, reason, requestId) {
  ctx.ui.notify(
    "BYSPACE_ENTRY_CAPTURE " + JSON.stringify({ reason, requestId, entries: getCapturedUserEntries(ctx) }),
    "info",
  );
}

function emitCommandResult(ctx, requestId, result) {
  ctx.ui.notify(
    "BYSPACE_COMMAND_RESULT " + JSON.stringify({ requestId, ...result }),
    result.ok ? "info" : "error",
  );
}

export default function byspaceIntegration(pi) {
  const submittedUserMessages = [];

  let prepared;
  let checkpoint;
  let projected = false;
  pi.on("before_agent_start", (event) => {
    prepared = event.messageType === "user" ? checkpointForPrompt(event.prompt) : undefined;
    checkpoint = undefined;
    projected = false;
  });
  pi.on("context_with_system", (event) => {
    // Old Pi sessions can contain envelopes persisted before message_end stripped them.
    const messages = event.messages.map(message => {
      if (message.role !== "user") return message;
      const previous = checkpointForPrompt(readTextContent(message.content));
      return previous ? stripCheckpoint(message, previous.suffix) : message;
    });
    if (checkpoint) {
      const head = messages[0];
      if (head?.role === "system") {
        const content = Array.isArray(head.content) ? head.content : [{ type: "text", text: head.content }];
        messages[0] = { ...head, content: [...content, { type: "text", text: "\n\n" + checkpoint.context }] };
      } else {
        messages.unshift({ role: "system", content: checkpoint.context, timestamp: 0 });
      }
      projected = true;
    }
    return { messages };
  });
  function confirmCheckpoint(_event, ctx) {
    if (!projected || !checkpoint) return;
    ctx.ui.notify("BYSPACE_PROVIDER_TURN_STARTED " + checkpoint.token, "info");
    checkpoint = undefined;
  }
  pi.on("after_provider_response", (event, ctx) => {
    if (event.status >= 200 && event.status < 300) confirmCheckpoint(event, ctx);
  });
  // WebSocket transports have no HTTP response hook.
  pi.on("provider_stream_event", confirmCheckpoint);
  pi.on("agent_settled", () => {
    prepared = undefined;
    checkpoint = undefined;
  });
  function emitSubmittedUserEntries(ctx) {
    const entries = ctx.sessionManager.getEntries();
    for (let index = 0; index < submittedUserMessages.length; index += 1) {
      const message = submittedUserMessages[index];
      // Pi assigns the entry ID after message_end and then persists this same message object.
      // Reference equality preserves the association even when another extension edits it.
      const entry = entries.find(
        (candidate) => candidate.type === "message" && candidate.message === message,
      );
      if (!entry) {
        continue;
      }
      submittedUserMessages.splice(index, 1);
      index -= 1;
      ctx.ui.notify(
        "BYSPACE_SUBMITTED_USER_ENTRY " + JSON.stringify({ entry: toCapturedUserEntry(entry) }),
        "info",
      );
    }
  }

  pi.on("session_start", async (_event, ctx) => {
    emitEntryCapture(ctx, "session_start");
  });

  pi.on("message_end", (event, ctx) => {
    const message = event.message;
    if (message.role === "user") {
      submittedUserMessages.push(message);
      if (prepared && readTextContent(message.content).includes(prepared.suffix)) {
        checkpoint = prepared;
        prepared = undefined;
        return { message: stripCheckpoint(message, checkpoint.suffix) };
      }
    } else if (message.role === "assistant" && message.stopReason !== "error" && message.stopReason !== "aborted") {
      // Custom transports may expose neither HTTP nor raw stream callbacks.
      confirmCheckpoint(event, ctx);
    }
  });

  pi.on("message_start", async (event, ctx) => {
    if (event.message?.role === "assistant") {
      emitSubmittedUserEntries(ctx);
    }
  });

  pi.on("turn_end", async (_event, ctx) => {
    emitSubmittedUserEntries(ctx);
    emitEntryCapture(ctx, "turn_end");
  });

  pi.registerCommand("byspace_capture", {
    description: "Internal BySpace entry capture bridge",
    handler: async (args, ctx) => {
      const payload = decodePayload(args.trim());
      emitEntryCapture(ctx, "command", payload.requestId);
    },
  });

  pi.registerCommand("byspace_notify", {
    description: "Deliver a background result without starting another turn",
    handler: async (args, ctx) => {
      const { text, requestId, customType = "byspace-notification", display = true } = decodePayload(args.trim());
      const message = { customType, content: text, display: display !== false, details: { messageId: requestId } };
      let active = ctx;
      try {
        await ctx.waitForIdle();
        const manager = ctx.sessionManager;
        const file = manager.getSessionFile();
        if (!file) throw new Error("Pi custom message requires a persistent session");
        if (!existsSync(file)) {
          // Pi buffers setup and custom entries until the first user or assistant
          // message. Resume its exact initial tree so Pi owns subsequent appends.
          const rows = [manager.getHeader(), ...manager.getEntries()];
          mkdirSync(dirname(file), { recursive: true });
          writeFileSync(file, rows.map(row => JSON.stringify(row) + "\n").join(""), { flag: "wx", mode: 0o600 });
          const { cancelled } = await ctx.switchSession(file, { withSession: async next => {
            active = next;
            await next.sendMessage(message, { triggerTurn: false });
          }});
          if (cancelled) throw new Error("Pi custom message session switch cancelled");
        } else {
          const previous = manager.getLeafId();
          pi.sendMessage(message, { triggerTurn: false });
          if (manager.getLeafId() === previous) throw new Error("Pi did not append custom message");
        }
        emitCommandResult(active, requestId, { ok: true });
      } catch (error) {
        emitCommandResult(active, requestId, { ok: false, error: String(error) });
      }
    },
  });

  pi.registerCommand("byspace_tree", {
    description: "Internal BySpace tree navigation bridge",
    handler: async (args, ctx) => {
      const payload = decodePayload(args.trim());
      try {
        const result = await ctx.navigateTree(payload.targetId, { summarize: false });
        emitEntryCapture(ctx, "tree_navigation");
        emitCommandResult(ctx, payload.requestId, { ok: true, result });
      } catch (error) {
        const message = error instanceof Error ? error.message : String(error);
        emitCommandResult(ctx, payload.requestId, { ok: false, error: message });
        throw error;
      }
    },
  });
}
`

// ToolPolicy narrows a session to a fixed set of tools and a fixed set of paths it may write.
// It is enforced by the extension — the active tool set is narrowed and every other call is
// blocked — never by prompt wording.
type ToolPolicy struct {
	// Tools are the only tools the session may call.
	Tools []string
	// WritableFiles are the only files the session may write, relative to Root or absolute.
	WritableFiles []string
	// WritableDirs are the only directories the session may write into, relative to Root or
	// absolute. Everything under one of them is writable.
	WritableDirs []string
	// Root is the directory relative paths resolve against: the session's working directory.
	Root string
}

// ExtensionOptions are the per-agent pieces baked into the generated extension.
type ExtensionOptions struct {
	SystemPrompt string
	MCPServers   map[string]sdk.MCPServerConfig
	// DisableTools makes the session tool-less. It is enforced by the extension — the active
	// tool set is emptied and every tool call is blocked — never by prompt wording.
	DisableTools bool
	// ProtectedPaths are runtime-owned files the session may read but never write: the Chief
	// journal and its cursors. A shell command or file tool that would write one is blocked.
	ProtectedPaths []string
	// ToolPolicy narrows the session to its own tools and writable paths. It takes precedence
	// over DisableTools and ProtectedPaths, which it subsumes.
	ToolPolicy *ToolPolicy
}

// piToolGuard is injected into a tool-less session's extension. setActiveTools empties the
// active set; the tool_call handler is the hard backstop for anything still reachable (tools a
// script can call directly, nested calls).
//
// The narrowing starts at session_start, never while the extension is still loading: pi stubs
// every action method with a thrower until the runtime is bound, so a load-time setActiveTools
// fails the extension and the session process exits before its first turn.
const piToolGuard = `  const byspaceDisableEveryTool = () => {
    if (typeof pi.setActiveTools === "function") {
      pi.setActiveTools([]);
    }
  };
  pi.on("session_start", async () => {
    byspaceDisableEveryTool();
  });
  pi.on("before_agent_start", async () => {
    byspaceDisableEveryTool();
  });
  pi.on("tool_call", async () => ({
    block: true,
    reason: "This BySpace session runs with every tool disabled.",
    terminate: true,
  }));
`

const piReadOnlyGuard = `  if (typeof pi.getActiveTools !== "function" || typeof pi.setActiveTools !== "function") {
    throw new Error("Pi cannot enforce the BySpace read-only tool policy.");
  }
  const byspaceReadActive = () => {
    try {
      const active = pi.getActiveTools();
      return Array.isArray(active) && active.includes("read");
    } catch {
      return false;
    }
  };
  const byspaceReadOnly = () => {
    pi.setActiveTools(byspaceReadActive() ? ["read"] : []);
  };
  pi.on("session_start", byspaceReadOnly);
  pi.on("before_agent_start", byspaceReadOnly);
  pi.on("tool_call", async (event) => {
    if (event?.toolName !== "read" || !byspaceReadActive()) {
      return { block: true, reason: "This BySpace session allows only an already active read tool." };
    }
  });
`

// piToolPolicyGuard is injected into a session's extension. setActiveTools narrows the active
// set; the tool_call handler is the hard backstop for whatever is still reachable (a tool a
// script calls directly, a nested call) and for every write outside the policy's paths. A blocked
// call tells the model why and lets the run carry on, so a mis-step costs a step, not the run.
//
// The narrowing starts at session_start, never while the extension is still loading: pi stubs
// every action method with a thrower until the runtime is bound, so a load-time setActiveTools
// fails the extension and the session process exits before its first turn.
func piToolPolicyGuard(policy ToolPolicy) (string, error) {
	tools := []string{}
	seen := map[string]bool{}
	for _, tool := range policy.Tools {
		name := strings.ToLower(strings.TrimSpace(tool))
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		tools = append(tools, name)
	}
	if len(tools) == 0 {
		return "", fmt.Errorf("pi tool policy needs at least one tool")
	}
	root := strings.TrimSpace(policy.Root)
	if root == "" {
		return "", fmt.Errorf("pi tool policy needs the root directory relative paths resolve against")
	}
	entries := []string{}
	for _, path := range append(append([]string{}, policy.WritableFiles...), policy.WritableDirs...) {
		if trimmed := strings.TrimSpace(path); trimmed != "" {
			entries = append(entries, trimmed)
		}
	}
	if len(entries) == 0 && len(tools) == 1 && tools[0] == "read" {
		// Intersect with Pi's current selection. Never enable an inactive tool,
		// including when a nested call bypasses the visible tool set.
		return piReadOnlyGuard, nil
	}
	if len(entries) == 0 {
		return "", fmt.Errorf("pi tool policy needs at least one writable path")
	}
	encode := func(value any) string {
		encoded, _ := json.Marshal(value)
		return string(encoded)
	}
	reason := "This BySpace session may only write " + strings.Join(entries, ", ") + "."
	return "  const byspacePolicyTools = new Set(" + encode(tools) + ");\n" +
		"  const byspacePolicyFiles = " + encode(policy.WritableFiles) + ";\n" +
		"  const byspacePolicyDirs = " + encode(policy.WritableDirs) + ";\n" +
		"  const byspacePolicyRawRoot = " + encode(root) + ";\n" +
		`  // The root is resolved like a path too, so a Windows root and a slash-spelled
  // target (or the other way round) compare as the same directory.
  const byspacePolicyRoot = (() => {
    const raw = byspacePolicyRawRoot.split("\\").join("/");
    return raw.startsWith("/") ? raw : "/" + raw;
  })();
` +
		`  const byspacePolicyFold = (value) => (process.platform === "win32" ? value.toLowerCase() : value);
  // The same resolution the file tools do, without touching the disk: relative paths hang off
  // the root, "." and ".." collapse, and Windows paths compare case-insensitively.
  const byspacePolicyNormalize = (value) => {
    const path = String(value).split("\\").join("/");
    const absolute = /^([A-Za-z]:)?\//.test(path);
    const full = absolute ? path : byspacePolicyRoot + "/" + path;
    const parts = [];
    for (const part of full.split("/")) {
      if (part === "" || part === ".") {
        continue;
      }
      if (part === "..") {
        parts.pop();
        continue;
      }
      parts.push(part);
    }
    return byspacePolicyFold("/" + parts.join("/"));
  };
  const byspacePolicyWritable = (value) => {
    if (typeof value !== "string" || value.trim() === "") {
      return false;
    }
    const target = byspacePolicyNormalize(value);
    if (byspacePolicyFiles.some((entry) => byspacePolicyNormalize(entry) === target)) {
      return true;
    }
    return byspacePolicyDirs.some((entry) => {
      const dir = byspacePolicyNormalize(entry);
      return target.startsWith(dir.endsWith("/") ? dir : dir + "/");
    });
  };
  const byspacePolicyApply = () => {
    if (typeof pi.setActiveTools === "function") {
      pi.setActiveTools(Array.from(byspacePolicyTools));
    }
  };
  pi.on("session_start", async () => {
    byspacePolicyApply();
  });
  pi.on("before_agent_start", async () => {
    byspacePolicyApply();
  });
  pi.on("tool_call", async (event) => {
    const toolName = typeof event?.toolName === "string" ? event.toolName.toLowerCase() : "";
    if (!byspacePolicyTools.has(toolName)) {
      return {
        block: true,
        reason: "This BySpace session may only use these tools: " + Array.from(byspacePolicyTools).join(", ") + ".",
      };
    }
    if (toolName !== "write" && toolName !== "edit") {
      return undefined;
    }
    const input = event && typeof event.input === "object" && event.input !== null ? event.input : {};
    const target = [input.path, input.file_path, input.filePath, input.file, input.filename, input.target_file].find(
      (value) => typeof value === "string",
    );
    if (typeof target !== "string" || !byspacePolicyWritable(target)) {
      return { block: true, reason: ` + encode(reason) + ` };
    }
    return undefined;
  });
` + "\n", nil
}

var piMCPName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// protectedFileNames reduces the protected paths to the file names the guard matches on, so a
// relative path, an absolute path and a Windows path all hit the same rule.
func protectedFileNames(paths []string) []string {
	seen := map[string]bool{}
	var names []string
	for _, path := range paths {
		name := strings.ToLower(strings.TrimSpace(path))
		if idx := strings.LastIndexAny(name, `/\\`); idx >= 0 {
			name = name[idx+1:]
		}
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// protectedWritePatterns returns the ways a command writes the named file. Reading it is not
// among them: the memory skill tells the agent to read the journal.
func protectedWritePatterns(name string) []string {
	q := regexp.QuoteMeta(name)
	end := `(?:["']|\b|$)`
	mutators := `(?:rm|mv|cp|ln|install|rsync|truncate|touch|shred|chmod|chown|sponge|unlink|rename)`
	inPlace := `\b(?:sed|perl|ruby)\b[^|;&<>]*(?:\s-[a-z]*i\b|--in-place)`
	writers := `(?:writefilesync|writefile|appendfilesync|appendfile|createwritestream|outputfilesync|outputfile|copyfilesync|copyfile|renamesync|unlinksync|rmsync|truncatesync)`
	return []string{
		// a redirection whose target is the file
		`(?:\d*|&)?>{1,2}\s*\|?\s*["']?[^|;&<>\s]*` + q + end,
		`\btee\b[^|;&<>]*` + q,
		`\bdd\b[^|;&<>]*\bof=\S*` + q,
		inPlace + `[^|;&<>]*` + q,
		`\b` + mutators + `\b[^|;&<>]*` + q,
		`\b(?:set-content|add-content|out-file|remove-item|move-item|copy-item|new-item|clear-content|rename-item)\b[^|;&<>]*` + q,
		// a write from inside the command itself
		`\b` + writers + `\b[^|;&<>]*` + q,
		q + `[^|;&<>]*\b` + writers + `\b`,
		q + `["']?\s*,\s*["'](?:w|a|x|r\+)\+?["']`,
	}
}

// piProtectedPathGuard is injected into the extension of a session that may read runtime-owned
// files but must not write them. The rules are deny patterns on the command text: a command that
// names a protected file and writes it is blocked, and one that only reads it is left alone.
func piProtectedPathGuard(paths []string) string {
	names := protectedFileNames(paths)
	if len(names) == 0 {
		return ""
	}
	encodedNames, _ := json.Marshal(names)
	patterns := make([]string, 0, len(names)*9)
	for _, name := range names {
		for _, pattern := range protectedWritePatterns(name) {
			encoded, _ := json.Marshal(pattern)
			patterns = append(patterns, "    new RegExp("+string(encoded)+", \"i\")")
		}
	}
	return "  const byspaceProtectedNames = " + string(encodedNames) + ";\n" +
		"  const byspaceProtectedReason = \"The journal and its cursors are written by the BySpace runtime only. Read them, and keep your own notes elsewhere.\";\n" +
		"  const byspaceProtectedWrite = [\n" + strings.Join(patterns, ",\n") + ",\n  ];\n" +
		`  const byspaceProtectedFile = (value) => {
    if (typeof value !== "string") {
      return false;
    }
    const lower = value.toLowerCase();
    return byspaceProtectedNames.some((name) => lower === name || lower.endsWith("/" + name) || lower.endsWith("\\" + name));
  };
  const byspaceProtectedShellWrite = (command) => {
    if (typeof command !== "string" || command === "") {
      return false;
    }
    const lower = command.toLowerCase();
    if (!byspaceProtectedNames.some((name) => lower.includes(name))) {
      return false;
    }
    return byspaceProtectedWrite.some((pattern) => pattern.test(command));
  };
  const byspaceProtectedShell = new Set(["bash", "shell", "exec", "terminal", "powershell"]);
  const byspaceProtectedFileTools = new Set(["write", "edit", "multiedit", "multi_edit", "apply_patch", "patch", "notebook_edit"]);
  pi.on("tool_call", async (event) => {
    const toolName = typeof event?.toolName === "string" ? event.toolName.toLowerCase() : "";
    const input = event && typeof event.input === "object" && event.input !== null ? event.input : {};
    if (byspaceProtectedShell.has(toolName)) {
      const command = [input.command, input.cmd, input.script].find((value) => typeof value === "string") || "";
      if (byspaceProtectedShellWrite(command)) {
        return { block: true, reason: byspaceProtectedReason };
      }
      return undefined;
    }
    if (!byspaceProtectedFileTools.has(toolName)) {
      return undefined;
    }
    const target = [input.path, input.file_path, input.filePath, input.file, input.filename, input.target_file].find((value) => typeof value === "string") || "";
    if (byspaceProtectedFile(target)) {
      return { block: true, reason: byspaceProtectedReason };
    }
    if (toolName === "apply_patch" || toolName === "patch") {
      const raw = JSON.stringify(input).toLowerCase();
      if (byspaceProtectedNames.some((name) => raw.includes(name))) {
        return { block: true, reason: byspaceProtectedReason };
      }
    }
    return undefined;
  });
`
}

func piMCPRegistrations(servers map[string]sdk.MCPServerConfig) (string, error) {
	names := make([]string, 0, len(servers))
	for name := range servers {
		names = append(names, name)
	}
	sort.Strings(names)
	var source strings.Builder
	for _, name := range names {
		if !piMCPName.MatchString(name) {
			return "", fmt.Errorf("pi built-in MCP cannot register server %q: names may only contain letters, digits, underscores, and hyphens", name)
		}
		server := servers[name]
		if server.Type == "sse" {
			return "", fmt.Errorf("pi built-in MCP cannot register SSE server %q: use streamable HTTP", name)
		}
		native := map[string]any{}
		if server.Type == "stdio" {
			native["command"] = server.Command
			if server.Args != nil {
				native["args"] = server.Args
			}
			if server.Env != nil {
				native["env"] = server.Env
			}
		} else {
			native["url"] = server.URL
			if server.Headers != nil {
				native["headers"] = server.Headers
			}
		}
		encodedName, _ := json.Marshal(name)
		encodedServer, _ := json.Marshal(native)
		fmt.Fprintf(&source, "  pi.registerMcpServer(%s, %s);\n", encodedName, encodedServer)
	}
	return source.String(), nil
}

// Bind the existing capture command to this generated extension instance.
// A stale or unguarded extension must not satisfy a restricted launch.
func guardedCaptureDescription(path string) string {
	return "Internal BySpace entry capture bridge (guard " + filepath.Base(filepath.Dir(path)) + ")"
}

// WriteIntegrationExtension materialises the extension into a temp dir and returns its path
// plus a cleanup function. Each agent gets its own copy: the MCP registrations and system
// prompt it carries belong to that agent.
func WriteIntegrationExtension(opts ExtensionOptions) (string, func(), error) {
	// An explicit override wins, which is how a user can inspect or patch the bridge.
	if override := strings.TrimSpace(os.Getenv("BYSPACE_PI_EXTENSION_PATH")); override != "" {
		if opts.DisableTools {
			return "", nil, fmt.Errorf("pi cannot disable every tool while BYSPACE_PI_EXTENSION_PATH is set: the override carries no guard")
		}
		if opts.ToolPolicy != nil {
			return "", nil, fmt.Errorf("pi cannot enforce a tool policy while BYSPACE_PI_EXTENSION_PATH is set: the override carries no guard")
		}
		return override, func() {}, nil
	}

	source := piIntegrationExtension
	insertGuard := func(guard string) {
		source = strings.Replace(source, "  function emitSubmittedUserEntries(ctx) {", guard+"\n  function emitSubmittedUserEntries(ctx) {", 1)
	}
	switch {
	case opts.ToolPolicy != nil:
		guard, err := piToolPolicyGuard(*opts.ToolPolicy)
		if err != nil {
			return "", nil, err
		}
		insertGuard(guard)
	case opts.DisableTools:
		insertGuard(piToolGuard)
	default:
		if guard := piProtectedPathGuard(opts.ProtectedPaths); guard != "" {
			insertGuard(guard)
		}
	}
	if len(opts.MCPServers) > 0 {
		registrations, err := piMCPRegistrations(opts.MCPServers)
		if err != nil {
			return "", nil, err
		}
		source = strings.Replace(source,
			"export default function byspaceIntegration(pi) {",
			"export default function byspaceIntegration(pi) {\n"+registrations, 1)
	}
	if prompt := strings.TrimSpace(opts.SystemPrompt); prompt != "" {
		promptJSON, _ := json.Marshal("\n\n" + prompt)
		source = strings.Replace(source,
			`  pi.on("session_start", async (_event, ctx) => {`,
			`  pi.on("before_agent_start", async (event) => ({
    systemPrompt: event.systemPrompt + `+string(promptJSON)+`,
  }));

  pi.on("session_start", async (_event, ctx) => {`, 1)
	}

	dir, err := os.MkdirTemp("", "byspace-pi-extension-")
	if err != nil {
		return "", nil, err
	}
	path := filepath.Join(dir, "byspace-integration.mjs")
	if opts.DisableTools || opts.ToolPolicy != nil {
		source = strings.Replace(source, `description: "Internal BySpace entry capture bridge"`,
			fmt.Sprintf("description: %q", guardedCaptureDescription(path)), 1)
	}
	if err := os.WriteFile(path, []byte(strings.TrimLeft(source, "\n")), 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	return path, func() { _ = os.RemoveAll(dir) }, nil
}
