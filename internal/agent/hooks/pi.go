package agenthooks

import "github.com/ByteTrue/byspace/internal/home"

// piExtensionMarker identifies the Pi extension as ours.
//
// The Node daemon wrote this exact first line, so an extension installed before the Go port is
// still recognised and can be refreshed or removed.
const piExtensionMarker = "// byspace.pi-terminal-activity"

// piExtensionSource is the Pi extension BySpace installs.
//
// Pi loads every file in its extensions directory, so the extension reports Pi's events straight
// to the daemon instead of spawning the CLI per event. Reports are queued because a slow "running"
// request landing after "idle" would leave the indicator stuck on.
const piExtensionSource = piExtensionMarker + `
const ownerPidKey = "` + home.PiTerminalHookOwnerPIDEnvKey + `";

// Keep one request in flight and only the latest state waiting behind it.
export function createReportQueue(sendReport) {
  let pendingReport;
  let reporting;

  async function flushReports() {
    while (pendingReport) {
      const next = pendingReport;
      pendingReport = undefined;
      try {
        await sendReport(next);
      } catch {}
    }
    reporting = undefined;
  }

  return {
    enqueue(next) {
      pendingReport = next;
      reporting ??= Promise.resolve().then(flushReports);
      return reporting;
    },
    wait() {
      return reporting ?? Promise.resolve();
    },
  };
}

async function sendReport(next) {
  await fetch(next.url, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({
      terminalId: next.terminalId,
      token: next.token,
      state: next.state,
    }),
    signal: AbortSignal.timeout(1_000),
  });
}

const reportQueue = createReportQueue(sendReport);

// The marker is inherited by Pi child processes so they do not register a second
// reporter for the same terminal. A marker left by a process that is gone is
// stale, not an owner: treating it as an owner makes this Pi report nothing at
// all, which looks exactly like "the terminal stopped showing running".
function ownerIsLive(ownerPid) {
  const pid = Number(ownerPid);
  if (!Number.isInteger(pid) || pid <= 0) return false;
  try {
    process.kill(pid, 0);
    return true;
  } catch (error) {
    return error?.code === "EPERM";
  }
}

function report(state) {
  const url =
    process.env.BYSPACE_TERMINAL_ACTIVITY_URL;
  const terminalId = process.env.BYSPACE_TERMINAL_ID;
  const token = process.env.BYSPACE_ACTIVITY_TOKEN;
  if (!url || !terminalId || !token) return reportQueue.wait();

  return reportQueue.enqueue({ url, terminalId, token, state });
}

export default function byspaceTerminalActivity(pi) {
  const ownerPid = process.env[ownerPidKey];
  if (ownerPid && ownerPid !== String(process.pid) && ownerIsLive(ownerPid)) return;
  process.env[ownerPidKey] = String(process.pid);

  // A ui_prompt_end with no run behind it means the user just closed an idle-time
  // dialog (extension pickers, config prompts). Reporting "running" there used to
  // wedge the terminal in working forever: no later run exists to settle it, and
  // Pi stays in the foreground so the shell's command-finished signal never fires.
  let runActive = false;

  pi.on("agent_start", () => {
    runActive = true;
    void report("running");
  });
  pi.on("ui_prompt_start", () => void report("needs-input"));
  pi.on("ui_prompt_end", () => void report(runActive ? "running" : "idle"));
  pi.on("agent_settled", () => {
    runActive = false;
    void report("idle");
  });
  pi.on("session_shutdown", () => {
    runActive = false;
    return report("idle");
  });
}
`
