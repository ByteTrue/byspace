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

  pi.on("message_end", async (event) => {
    if (event.message?.role === "user") {
      submittedUserMessages.push(event.message);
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

// ExtensionOptions are the per-agent pieces baked into the generated extension.
type ExtensionOptions struct {
	SystemPrompt string
	MCPServers   map[string]sdk.MCPServerConfig
	// DisableTools makes the session tool-less. It is enforced by the extension — the active
	// tool set is emptied and every tool call is blocked — never by prompt wording.
	DisableTools bool
}

// piToolGuard is injected into a tool-less session's extension. setActiveTools empties the
// active set; the tool_call handler is the hard backstop for anything still reachable (tools a
// script can call directly, nested calls).
const piToolGuard = `  const byspaceDisableEveryTool = () => {
    if (typeof pi.setActiveTools === "function") {
      pi.setActiveTools([]);
    }
  };
  byspaceDisableEveryTool();
  pi.on("before_agent_start", async () => {
    byspaceDisableEveryTool();
  });
  pi.on("tool_call", async () => ({
    block: true,
    reason: "This BySpace session runs with every tool disabled.",
    terminate: true,
  }));
`

var piMCPName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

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

// WriteIntegrationExtension materialises the extension into a temp dir and returns its path
// plus a cleanup function. Each agent gets its own copy: the MCP registrations and system
// prompt it carries belong to that agent.
func WriteIntegrationExtension(opts ExtensionOptions) (string, func(), error) {
	// An explicit override wins, which is how a user can inspect or patch the bridge.
	if override := strings.TrimSpace(os.Getenv("BYSPACE_PI_EXTENSION_PATH")); override != "" {
		if opts.DisableTools {
			return "", nil, fmt.Errorf("pi cannot disable every tool while BYSPACE_PI_EXTENSION_PATH is set: the override carries no guard")
		}
		return override, func() {}, nil
	}

	source := piIntegrationExtension
	if opts.DisableTools {
		source = strings.Replace(source,
			"export default function byspaceIntegration(pi) {",
			"export default function byspaceIntegration(pi) {\n"+piToolGuard, 1)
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
	if err := os.WriteFile(path, []byte(strings.TrimLeft(source, "\n")), 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	return path, func() { _ = os.RemoveAll(dir) }, nil
}
