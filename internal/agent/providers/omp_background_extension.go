package providers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// OMP 19.4.4 exposes owner-scoped ctx.cancelAsyncJob (see docs/providers.md).
// The private per-runtime mailbox keeps its structured calls out of prompt, shell,
// tool, and permission channels. Older extension contexts remain inventory-only.
// Append instructions after discovery, never override native APPEND_SYSTEM.md.
const ompBackgroundExtension = `
import { readFileSync, writeFileSync, renameSync, unlinkSync } from "node:fs";
import { randomUUID } from "node:crypto";
import { join } from "node:path";
const STATUS = "byspace:background-work";
const APPEND = __APPEND__;
const DIRECTORY = __DIRECTORY__;
const REQUEST = join(DIRECTORY, "control-request.json");
const RESPONSE = join(DIRECTORY, "control-response.json");
const SAFE_ID = /^[A-Za-z0-9_.:-]+$/;
export default function byspaceBackground(pi) {
  let timer;
  let current;
  function stop() {
    current = undefined;
    clearInterval(timer);
    timer = undefined;
  }
  function readJobs(state) {
    const snapshot = state.ctx.getAsyncJobSnapshot();
    if (!snapshot || !Array.isArray(snapshot.running)) throw new Error("invalid inventory");
    const seen = new Set();
    for (const job of snapshot.running) {
      if (!job || typeof job.id !== "string" || !job.id.trim() || seen.has(job.id) || typeof job.type !== "string" || !job.type.trim() || typeof job.label !== "string") throw new Error("ambiguous inventory");
      seen.add(job.id);
    }
    return snapshot.running;
  }
  function control(state) {
    if (typeof state.ctx.cancelAsyncJob !== "function" || !state.sessionId) return undefined;
    return { v: 1, capability: "cancelAsyncJob", generation: state.generation, sessionId: state.sessionId };
  }
  function publish(state) {
    if (current !== state) return;
    let text;
    try {
      const jobs = readJobs(state).map(job => ({
        id: job.id, type: job.type, label: job.label,
        ...(job.intent === undefined ? {} : { intent: job.intent }),
        ...(job.command === undefined ? {} : { command: job.command }),
      }));
      text = JSON.stringify({ v: 1, jobs, control: control(state) });
    } catch {
      // Invalid inventory is not proof of no work, and must still veto collection.
      text = JSON.stringify({ v: 1, jobs: null });
    }
    if (current === state) state.ctx.ui.setStatus(STATUS, text);
  }
  function receive(state) {
    let request;
    try { request = JSON.parse(readFileSync(REQUEST, "utf8")); }
    catch { return; }
    if (typeof request.requestId !== "string" || !/^[A-Za-z0-9_.-]{1,160}$/.test(request.requestId) || request.requestId === state.handled) return;
    state.handled = request.requestId;
    const result = { v: 1, requestId: request.requestId, generation: state.generation, sessionId: state.sessionId, accepted: false };
    try {
      if (current !== state || request.v !== 1 || request.generation !== state.generation || request.sessionId !== state.sessionId) throw new Error("OMP background-job session changed");
      if (!control(state)) throw new Error("OMP has no structured background-job stop capability");
      if (typeof request.jobId !== "string" || !SAFE_ID.test(request.jobId)) throw new Error("Invalid OMP background-job id");
      const job = readJobs(state).find(job => job.id === request.jobId && job.type !== "task");
      if (current !== state || state.ctx.sessionManager.getSessionId() !== state.sessionId) throw new Error("OMP background-job session changed");
      if (!job) throw new Error("OMP background job is no longer running");
      if (state.ctx.cancelAsyncJob(job.id) !== true) throw new Error("OMP background job was not cancelled");
      result.accepted = true;
    } catch (error) {
      result.error = error instanceof Error ? error.message : String(error);
    }
    if (current !== state) return;
    const temporary = join(DIRECTORY, randomUUID() + ".tmp");
    try {
      writeFileSync(temporary, JSON.stringify(result), { mode: 0o600 });
      renameSync(temporary, RESPONSE);
    } finally {
      try { unlinkSync(temporary); } catch {}
    }
  }
  function start(ctx) {
    stop();
    if (typeof ctx.getAsyncJobSnapshot !== "function") return;
    const sessionId = ctx.sessionManager?.getSessionId?.();
    const state = { ctx, generation: randomUUID(), sessionId: typeof sessionId === "string" ? sessionId : "", handled: "" };
    current = state;
    function tick() {
      // Small private control files only; no shell/CLI invocation or model turn.
      try { receive(state); } catch {}
      publish(state);
    }
    tick();
    // Re-publish for a host subscribing after session_start. The host deduplicates
    // before recording activity, so unchanged rosters cannot prevent collection.
    timer = setInterval(tick, 250);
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
	directoryJSON, _ := json.Marshal(dir)
	source := strings.Replace(ompBackgroundExtension, "__APPEND__", string(appendJSON), 1)
	source = strings.Replace(source, "__DIRECTORY__", string(directoryJSON), 1)
	path := filepath.Join(dir, "background.mjs")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		cleanup()
		return "", nil, err
	}
	return path, cleanup, nil
}
