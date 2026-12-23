// Controlled native OMP peer for the public v19.4.4 extension-context contract.
// It loads BySpace's actual generated module, exposes an owner-scoped native cancel,
// and speaks JSONL RPC. No model, provider CLI, accounts, network or shell execution.
import { EventEmitter } from "node:events";
import { readFileSync, appendFileSync } from "node:fs";
import { createInterface } from "node:readline";
import { pathToFileURL } from "node:url";

const extensionIndex = process.argv.indexOf("--extension");
if (extensionIndex < 0 || !process.argv[extensionIndex + 1]) throw new Error("Missing extension");
const log = process.env.BYSPACE_OMP_PEER_LOG;
const mode = process.env.BYSPACE_OMP_PEER_MODE;
const controlPath = process.env.BYSPACE_OMP_PEER_CONTROL;
const send = (value) => process.stdout.write(JSON.stringify(value) + "\n");
const record = (value) => appendFileSync(log, JSON.stringify(value) + "\n");
let jobs = [{ id: "job-1", type: "bash", label: "Build", command: "fixture-build" }];
let sessionId = "owned-native-session";
let activeCancelMode = mode;
function refreshControl() {
  if (!controlPath) return;
  const control = JSON.parse(readFileSync(controlPath, "utf8"));
  if (control.sessionId && control.sessionId !== sessionId) {
    sessionId = control.sessionId;
    host.emit("session_switch", {}, context());
  }
  if (Array.isArray(control.jobs)) jobs = control.jobs;
  activeCancelMode = control.cancelMode ?? mode;
}
function context() {
  return {
    sessionManager: { getSessionId: () => sessionId },
    getAsyncJobSnapshot: () => {
      refreshControl();
      return { running: jobs };
    },
    ...(mode === "unsupported"
      ? {}
      : {
          cancelAsyncJob(id) {
            record({ nativeCancel: id, sessionId });
            if (activeCancelMode === "throw") throw new Error("native cancellation failed");
            if (activeCancelMode === "denied") return false;
            if (activeCancelMode !== "lingering") jobs = jobs.filter((job) => job.id !== id);
            return true;
          },
        }),
    ui: {
      setStatus(statusKey, statusText) {
        send({ type: "extension_ui_request", method: "setStatus", statusKey, statusText });
      },
    },
  };
}
const host = new EventEmitter();
const { default: extension } = await import(pathToFileURL(process.argv[extensionIndex + 1]));
extension(host);
host.emit("session_start", {}, context());
send({ type: "ready", protocolVersion: 1 });
const input = createInterface({ input: process.stdin });
input.on("line", (line) => {
  const request = JSON.parse(line);
  record(request);
  if (request.type === "prompt" || request.type === "bash") {
    throw new Error("Control must not reach a prompt or shell route");
  }
  let data = {};
  if (request.type === "get_state") {
    refreshControl();
    data = {
      sessionId,
      sessionFile: "owned-native-session.jsonl",
      isSettled: true,
      hasPendingAsyncWork: false,
      isStreaming: false,
      isCompacting: false,
      queuedMessageCount: 0,
    };
  }
  send({ type: "response", command: request.type, id: request.id, success: true, data });
});
input.on("close", () => {
  host.emit("session_shutdown");
  process.exit(0);
});
