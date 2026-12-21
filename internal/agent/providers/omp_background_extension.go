package providers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// OMP releases expose the roster only through extension context. Do not use --system-prompt
// or --append-system-prompt: those override OMP's own APPEND_SYSTEM.md discovery on older
// releases. The hook appends after discovery, including the array-shaped newer prompt.
const ompBackgroundExtension = `
const STATUS = "byspace:background-work";
const APPEND = __APPEND__;
export default function byspaceBackground(pi) {
  let timer;
  function stop() {
    clearInterval(timer);
    timer = undefined;
  }
  function start(ctx) {
    stop();
    // Older runtimes have no inventory API. Absence is not an empty roster.
    if (typeof ctx.getAsyncJobSnapshot !== "function") return;
    function publish() {
      let text;
      try {
        const snapshot = ctx.getAsyncJobSnapshot();
        if (!snapshot || !Array.isArray(snapshot.running)) throw new Error("invalid inventory");
        const jobs = snapshot.running.map(job => ({
          id: job.id, type: job.type, label: job.label,
          ...(job.intent === undefined ? {} : { intent: job.intent }),
          ...(job.command === undefined ? {} : { command: job.command }),
        }));
        text = JSON.stringify({ v: 1, jobs });
      } catch {
        // Invalidate an earlier roster rather than claiming malformed native state is empty.
        text = JSON.stringify({ v: 1, jobs: null });
      }
      // session_start may precede the host's native subscription during negotiation.
      // Re-publish so a late subscriber gets the current roster; the host deduplicates
      // before recording activity, so an unchanged inventory cannot keep a runtime alive.
      ctx.ui.setStatus(STATUS, text);
    }
    publish();
    timer = setInterval(publish, 250);
    timer.unref?.();
  }
  if (APPEND) pi.on("before_agent_start", event => ({
    systemPrompt: Array.isArray(event.systemPrompt)
      ? [...event.systemPrompt, APPEND]
      : event.systemPrompt + "\n\n" + APPEND,
  }));
  pi.on("session_start", (_event, ctx) => start(ctx));
  pi.on("session_switch", (_event, ctx) => start(ctx));
  pi.on("session_shutdown", stop);
}
`

func writeOMPBackgroundExtension(prompt string) (string, func(), error) {
	dir, err := os.MkdirTemp("", "byspace-omp-extension-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	appendJSON, _ := json.Marshal(strings.TrimSpace(prompt))
	source := strings.Replace(ompBackgroundExtension, "__APPEND__", string(appendJSON), 1)
	path := filepath.Join(dir, "background.mjs")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		cleanup()
		return "", nil, err
	}
	return path, cleanup, nil
}
