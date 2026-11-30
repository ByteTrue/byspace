package agenthooks

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ByteTrue/byspace/internal/home"
)

// openCodePluginMarker identifies the plugin file as ours.
//
// A plugin file is the whole file, not an entry in a list, so the marker is the first line. Without
// it a user's own `byspace-terminal-activity.js` would be overwritten: same name, different code.
const openCodePluginMarker = "// Installed by BySpace for terminal activity reporting."

// openCodePluginSource is the plugin opencode loads.
//
// The plugin's job is narrow: turn opencode's session and permission events into `byspace hooks`
// calls. It enqueues reports instead of firing them inline so an older "busy" report cannot land
// after a newer "idle" one and leave the indicator stuck on running.
const openCodePluginSource = openCodePluginMarker + `
// Both generations discover this file but call different entrypoints: OpenCode 1 calls
// server(), OpenCode 2 calls setup(). Keep their event contracts separate: V1 publishes status
// snapshots, V2 publishes execution transitions.
const V1_STATUS_EVENTS = {
  busy: "session.status.busy",
  retry: "session.status.retry",
  idle: "session.status.idle",
};

const V2_EVENTS = {
  "session.execution.started": "session.status.busy",
  "session.execution.succeeded": "session.status.idle",
  "session.execution.failed": "session.status.idle",
  "session.execution.interrupted": "session.status.idle",
  "permission.asked": "permission.asked",
  "permission.replied": "permission.replied",
};

function byspaceEventForV1(event) {
  const type = event.type;
  if (type === "permission.asked") return "permission.asked";
  if (type === "permission.replied") return "permission.replied";
  if (type !== "session.status") return null;
  return V1_STATUS_EVENTS[event.properties.status.type] ?? null;
}

// Serialised so reports keep their order: without the queue an old busy report can arrive after
// an idle one and the indicator shows a finished agent as still working.
let pendingHook = Promise.resolve();

function runBySpaceHook(event) {
  if (!process.env.BYSPACE_TERMINAL_ID) return;
  pendingHook = pendingHook.then(async () => {
    try {
      const { spawn } = await import("node:child_process");
      const cli = process.env.BYSPACE_HOOK_CLI || "byspace";
      await new Promise((resolve) => {
        const child = spawn(cli, ["hooks", "opencode", event], { stdio: "ignore" });
        child.on("exit", resolve);
        child.on("error", resolve);
      });
    } catch {}
  });
  return pendingHook;
}

export default {
  id: "byspace-terminal-activity",
  server() {
    return {
      event: async ({ event }) => {
        const byspaceEvent = byspaceEventForV1(event);
        if (byspaceEvent) await runBySpaceHook(byspaceEvent);
      },
    };
  },
  setup(ctx) {
    const controller = new AbortController();
    void (async () => {
      for await (const event of ctx.event.subscribe({ signal: controller.signal })) {
        const byspaceEvent = V2_EVENTS[event.type];
        if (byspaceEvent) await runBySpaceHook(byspaceEvent);
      }
    })().catch(() => {});
    return () => controller.abort();
  },
};
`

// installPluginFile writes the provider's plugin.
func installPluginFile(p Provider) error {
	// An empty marker matches every file, so a misconfigured provider would overwrite whatever
	// sits at its path.
	if p.OwnedFileMarker == "" || p.Source == "" {
		return fmt.Errorf("provider %s has no plugin marker or source", p.ID)
	}
	// Uninstall only recognises the marker. A source without it would write a file that BySpace
	// could never remove.
	if !strings.Contains(p.Source, p.OwnedFileMarker) {
		return fmt.Errorf("provider %s plugin source does not contain its marker", p.ID)
	}
	path, err := p.ConfigPath()
	if err != nil {
		return err
	}

	// Refuse to overwrite a file we did not write: same filename, possibly the user's own plugin.
	if existing, readErr := os.ReadFile(path); readErr == nil {
		if !strings.Contains(string(existing), p.OwnedFileMarker) {
			return fmt.Errorf(
				"%s exists and was not written by BySpace; move it aside to let BySpace install its hooks", path)
		}
		if string(existing) == p.Source {
			return nil
		}
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return home.WriteAtomic(path, []byte(p.Source), 0o644)
}

// uninstallPluginFile removes the plugin if it is ours.
func uninstallPluginFile(p Provider) error {
	if p.OwnedFileMarker == "" {
		return fmt.Errorf("provider %s has no plugin marker", p.ID)
	}
	path, err := p.ConfigPath()
	if err != nil {
		return err
	}
	existing, readErr := os.ReadFile(path)
	if readErr != nil {
		if os.IsNotExist(readErr) {
			return nil
		}
		return readErr
	}
	if !strings.Contains(string(existing), p.OwnedFileMarker) {
		// Not ours: leave it. Deleting someone else's plugin because it shares a name would be
		// the same mistake as overwriting it.
		return nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
