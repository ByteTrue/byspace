import assert from "node:assert/strict";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { resolve } from "node:path";
import { getActiveResourcesInfo } from "node:process";
import { setTimeout as delay } from "node:timers/promises";
import { BySpaceClientError, DaemonRpcError, createBySpaceClient } from "@bytetrue/sdk";
import { openScopeController } from "./scope.mjs";

const [url, serverId] = process.argv.slice(2);
const checkout = resolve("checkout");
const sibling = resolve("sibling");
await mkdir(checkout);
await mkdir(sibling);
await writeFile(resolve(checkout, "sentinel.txt"), "shared checkout edits");
await writeFile(
  resolve(checkout, "byspace.json"),
  JSON.stringify({
    scripts: {
      sibling: `${process.platform === "win32" ? "" : "exec "}node --no-warnings -e "console.log('second session'); console.log(process.pid); process.stdin.resume()"`,
      observe:
        "node --no-warnings -e \"process.stdout.on('resize', () => console.log(process.stdout.rows + 'x' + process.stdout.columns)); console.log('first'); console.log('tail'); process.stdin.resume()\"",
    },
  }),
);

const owner = createBySpaceClient({ url, reconnect: false });
const interrupted = createBySpaceClient({ url, reconnect: false });
const scoped = createBySpaceClient({ url, reconnect: false });
let controller: Awaited<ReturnType<typeof openScopeController>> | undefined;

async function until<T>(read: () => Promise<T>, accept: (value: T) => boolean, label: string) {
  const deadline = Date.now() + 10_000;
  do {
    const value = await read();
    if (accept(value)) return value;
    await delay(25);
  } while (Date.now() < deadline);
  throw new Error(`Timed out waiting for ${label}`);
}

function rpcCode(code: string) {
  return (error: unknown) => error instanceof DaemonRpcError && error.code === code;
}

try {
  await owner.connect();
  assert.equal((await owner.getDaemonStatus()).serverId, serverId);
  const added = await owner.workspace.addProject(checkout);
  assert.equal(added.error, null);
  assert.equal(added.project?.projectRootPath, checkout);
  const projectId = added.project.projectId;
  const filter = { filter: { projectId } };
  const fetchProject = () => owner.workspace.fetchWorkspaces(filter);
  assert.deepEqual((await fetchProject()).entries, []);

  const { workspace, error: openError } = await owner.workspace.openProject(checkout);
  assert.equal(openError, null);
  assert.equal(workspace?.workspaceDirectory, checkout);
  assert.equal(workspace.projectId, projectId);
  assert.equal((await owner.workspace.openProject(checkout)).workspace?.id, workspace.id);
  assert.equal((await owner.workspace.openProject(resolve("missing"))).workspace, null);
  assert.ok(
    (await owner.workspace.listProjects()).projects.some(
      (project) => project.projectId === projectId,
    ),
  );
  const other = (
    await owner.workspace.createWorkspace({ source: { kind: "directory", path: sibling } })
  ).workspace;
  assert.ok(other);
  assert.notEqual(other.projectId, projectId);
  console.log("Project add created zero Workspaces; open reused the intended record");

  const assign = (workspaceId: string, name: string, requestId?: string) => ({
    workspaceId,
    label: { name, color: "teal" as const },
    assigned: true,
    requestId,
  });
  await owner.workspace.setWorkspaceLabel(assign(other.id, "Sibling label"));
  await interrupted.connect();
  const edit = assign(workspace.id, "Consumer label", "sdk-scoped-label");
  const delivery = assert.rejects(interrupted.workspace.setWorkspaceLabel(edit));
  await interrupted.close();
  await delivery;
  await owner.workspace.setWorkspaceLabel(assign(workspace.id, "Another client's label"));
  assert.deepEqual((await owner.workspace.setWorkspaceLabel(edit)).workspaceLabels.sort(), [
    "Another client's label",
    "Consumer label",
  ]);
  assert.deepEqual(
    (await owner.workspace.fetchWorkspaces({ filter: { projectId: other.projectId } })).entries[0]
      .labels,
    ["Sibling label"],
  );

  assert.deepEqual(
    (await owner.workspace.listWorkspaceScripts(workspace.id)).scripts
      ?.map(({ scriptName }) => scriptName)
      .sort(),
    ["observe", "sibling"],
  );
  const missingScript = await owner.workspace.startWorkspaceScript(workspace.id, "missing");
  assert.equal(missingScript.terminalId, null);
  assert.ok(missingScript.error);
  const scriptOperation = await owner.workspace.startWorkspaceScript(workspace.id, "observe");
  assert.equal(scriptOperation.error, null);
  assert.equal(scriptOperation.script?.lifecycle, "running");
  const sessionId = scriptOperation.terminalId;
  assert.ok(sessionId);

  const viewer = createBySpaceClient({ url, reconnect: false });
  try {
    await viewer.connect();
    const decoder = new TextDecoder();
    let output = "";
    const unsubscribe = viewer.terminal.onOutput(sessionId, (bytes) => {
      output += decoder.decode(bytes, { stream: true });
    });
    const attached = await viewer.terminal.attach(sessionId);
    assert.equal(attached.error, null);
    assert.equal(attached.terminalId, sessionId);
    await until(
      async () => output,
      (value) => value.includes("tail"),
      "Terminal output",
    );
    viewer.terminal.resize(sessionId, { rows: 28, cols: 100, intent: "claim" });
    await until(
      async () => output,
      (value) => value.includes("28x100"),
      "resize output",
    );
    viewer.terminal.detach(sessionId);
    unsubscribe();
    // Disconnect the viewer while the script is still running. The Host owns the process.
    await viewer.terminal.attach(sessionId);
  } finally {
    await viewer.close();
  }
  const stopped = await owner.workspace.stopWorkspaceScript(workspace.id, "observe");
  assert.equal(stopped.error, null);
  assert.equal(stopped.script?.lifecycle, "stopped");
  assert.deepEqual(
    (await owner.terminal.capture(sessionId, { start: -2, stripAnsi: true })).lines,
    ["tail", "28x100"],
  );
  const terminalScope = { cwd: checkout, workspaceId: workspace.id };
  assert.ok(
    (await owner.terminal.list(terminalScope)).terminals.some(({ id }) => id === sessionId),
  );

  const siblingScript = await owner.workspace.startWorkspaceScript(workspace.id, "sibling");
  assert.equal(siblingScript.error, null);
  const siblingTerminalId = siblingScript.terminalId;
  assert.ok(siblingTerminalId);
  assert.equal((await owner.terminal.close(sessionId)).success, true);
  await assert.rejects(owner.terminal.capture(sessionId), rpcCode("handler_error"));
  assert.equal((await owner.terminal.attach(sessionId)).error, "Terminal not found");
  const siblingRows = await until(
    () => owner.terminal.capture(siblingTerminalId, { stripAnsi: true }),
    ({ lines }) => lines[0] === "second session" && /^\d+$/.test(lines[1]),
    "sibling Terminal output",
  );
  const terminalPid = Number(siblingRows.lines[1]);
  console.log(
    "Read retained rows from a stopped script, closed its exact Terminal, and kept the sibling live",
  );

  const cadence = { type: "cron", expression: "0 0 29 2 *", timezone: "America/New_York" } as const;
  const config = {
    provider: "mock",
    model: "e2e-fast-stream",
    cwd: checkout,
    isolation: "local",
    archiveOnFinish: false,
  } as const;
  const { schedule } = await owner.schedules.scheduleCreate({
    name: "Consumer schedule",
    prompt: "Synthetic SDK schedule",
    cadence,
    target: { type: "new-agent", config },
    runOnCreate: false,
    maxRuns: 2,
  });
  assert.ok(schedule);
  assert.equal(schedule.target.type, "new-agent");
  assert.equal(schedule.target.config.cwd, checkout);
  const selection = { id: schedule.id };
  assert.equal((await owner.schedules.schedulePause(selection)).schedule?.status, "paused");
  const editor = createBySpaceClient({ url, serverId, reconnect: false });
  try {
    await editor.connect();
    const stale = (await editor.schedules.scheduleInspect(selection)).schedule;
    assert.ok(stale);
    const edited = await owner.schedules.scheduleUpdate({
      ...selection,
      expectedRevision: schedule.revision,
      name: "Edited schedule",
      cadence: { ...cadence, expression: "30 1 1 1 *" },
    });
    assert.equal(edited.schedule?.name, "Edited schedule");
    assert.equal(edited.schedule.status, "paused");
    await assert.rejects(
      owner.schedules.scheduleUpdate({
        ...selection,
        expectedRevision: edited.schedule.revision,
        name: "Invalid edit",
        cadence: { ...cadence, expression: "impossible" },
      }),
      rpcCode("schedule_request_failed"),
    );
    assert.deepEqual((await owner.schedules.scheduleInspect(selection)).schedule, edited.schedule);
    await assert.rejects(
      editor.schedules.scheduleUpdate({
        ...selection,
        expectedRevision: stale.revision,
        name: "Stale edit",
      }),
      rpcCode("schedule_edit_conflict"),
    );
    const latest = (await editor.schedules.scheduleInspect(selection)).schedule;
    assert.ok(latest);
    assert.deepEqual(latest, edited.schedule);
    const recovered = await editor.schedules.scheduleUpdate({
      ...selection,
      expectedRevision: latest.revision,
      name: "Reviewed edit",
    });
    assert.equal(recovered.schedule?.name, "Reviewed edit");
    assert.deepEqual(recovered.schedule.cadence, edited.schedule.cadence);
    assert.equal(recovered.schedule.status, "paused");
    assert.notEqual(recovered.schedule.revision, latest.revision);
    console.log(
      "Rejected a stale edit and preserved the winning cadence after conditional recovery",
    );
  } finally {
    await editor.close();
  }
  assert.equal((await owner.schedules.scheduleResume(selection)).schedule?.status, "active");
  await assert.rejects(
    owner.schedules.scheduleInspect({ id: "missing-schedule" }),
    rpcCode("schedule_request_failed"),
  );

  const initiator = createBySpaceClient({ url, reconnect: false });
  try {
    await initiator.connect();
    const unknownDelivery = assert.rejects(initiator.schedules.scheduleRunOnce(selection));
    await until(
      () => owner.schedules.scheduleLogs(selection),
      ({ runs }) => runs.some(({ status }) => status === "running"),
      "admitted manual run",
    );
    await initiator.close();
    await unknownDelivery;
  } finally {
    await initiator.close();
  }
  const first = await until(
    () => owner.schedules.scheduleLogs(selection),
    ({ runs }) => runs.length === 1 && runs[0].status === "succeeded",
    "successful run after client interruption",
  );
  const firstRun = first.runs[0];
  assert.ok(firstRun.agentId && firstRun.workspaceId && firstRun.endedAt);
  const second = await owner.schedules.scheduleRunOnce(selection);
  assert.equal(second.schedule?.runs.length, 2);
  const secondRun = second.schedule.runs.find(({ id }) => id !== firstRun.id);
  assert.equal(secondRun?.status, "succeeded");
  assert.ok(secondRun.agentId && secondRun.workspaceId && secondRun.endedAt);
  const runWorkspaceId = firstRun.workspaceId;
  const siblingRunWorkspaceId = secondRun.workspaceId;
  const ids = [workspace.id, runWorkspaceId, siblingRunWorkspaceId].sort();
  assert.deepEqual(
    (await fetchProject()).entries
      .map((entry) => {
        assert.equal(entry.workspaceDirectory, checkout);
        return entry.id;
      })
      .sort(),
    ids,
  );
  assert.equal((await owner.schedules.schedulePause(selection)).schedule?.status, "paused");
  console.log(
    "Edited, resumed, and paused explicitly; reconciled a lost run reply by reading its single recorded outcome",
  );

  const foreignSchedule = (
    await owner.schedules.scheduleCreate({
      name: "Sibling Project schedule",
      prompt: "Synthetic sibling schedule",
      cadence,
      target: { type: "new-agent", config: { ...config, cwd: sibling } },
      runOnCreate: false,
    })
  ).schedule;
  assert.ok(foreignSchedule);
  controller = await openScopeController(url);
  const existing = await controller.sessions();
  await scoped.connect();
  const scopedSession = (await controller.sessions()).find((id) => !existing.includes(id));
  assert.ok(scopedSession);
  await controller.grant(scopedSession, projectId, workspace.id, checkout);
  assert.deepEqual(
    (await scoped.workspace.fetchWorkspaces(filter)).entries.map(({ id }) => id),
    [workspace.id],
  );
  assert.equal(
    (await scoped.terminal.capture(siblingTerminalId, { stripAnsi: true })).terminalId,
    siblingTerminalId,
  );
  await assert.rejects(
    scoped.workspace.setWorkspaceLabel(assign(runWorkspaceId, "Denied label")),
    rpcCode("access_denied"),
  );
  await assert.rejects(scoped.workspace.openProject(sibling), rpcCode("access_denied"));
  await assert.rejects(
    scoped.terminal.list({ cwd: checkout, workspaceId: runWorkspaceId }),
    rpcCode("access_denied"),
  );
  assert.deepEqual((await scoped.schedules.scheduleLogs(selection)).runs, []);
  await assert.rejects(
    scoped.schedules.schedulePause({ id: foreignSchedule.id }),
    rpcCode("access_denied"),
  );
  await scoped.close();
  assert.equal(
    (await owner.schedules.scheduleInspect({ id: foreignSchedule.id })).schedule?.status,
    "active",
  );
  assert.equal(
    (await owner.schedules.scheduleDelete({ id: foreignSchedule.id })).scheduleId,
    foreignSchedule.id,
  );
  console.log("A grant for the ordinary Workspace refused sibling IDs even on the same directory");

  const review = await owner.workspace.previewWorkspaceArchive(runWorkspaceId);
  assert.deepEqual(
    review.workspaces.map(({ workspaceId, shared, dispose }) => ({ workspaceId, shared, dispose })),
    [{ workspaceId: runWorkspaceId, shared: true, dispose: false }],
  );
  const archived = await owner.workspace.archiveWorkspace(runWorkspaceId, review.revision);
  assert.equal(archived.error, null);
  assert.equal(archived.workspaceId, runWorkspaceId);
  assert.ok(archived.archivedAt);
  assert.deepEqual(
    (await fetchProject()).entries.map(({ id }) => id).sort(),
    [workspace.id, siblingRunWorkspaceId].sort(),
  );
  const recovery = await owner.workspace.inspectWorkspaceRecovery(runWorkspaceId);
  assert.equal(recovery.kind, "recoverable");
  assert.equal(recovery.action, "unarchive");
  await owner.workspace.restoreWorkspace({
    workspaceId: runWorkspaceId,
    expectedAction: recovery.action,
  });
  assert.deepEqual((await fetchProject()).entries.map(({ id }) => id).sort(), ids);
  assert.equal(await readFile(resolve(checkout, "sentinel.txt"), "utf8"), "shared checkout edits");
  assert.ok(
    (await owner.terminal.list(terminalScope)).terminals.some(({ id }) => id === siblingTerminalId),
  );
  assert.equal(process.kill(terminalPid, 0), true);
  let exited = false;
  const unsubscribeExit = owner.terminal.onExit(siblingTerminalId, () => {
    exited = true;
  });
  assert.equal((await owner.terminal.attach(siblingTerminalId)).error, null);
  try {
    assert.equal((await owner.terminal.close(siblingTerminalId)).success, true);
    await until(async () => exited, Boolean, "selected Terminal exit");
    assert.throws(() => process.kill(terminalPid, 0), { code: "ESRCH" });
  } finally {
    unsubscribeExit();
  }
  assert.equal((await owner.schedules.scheduleDelete(selection)).scheduleId, schedule.id);
  assert.ok(!(await owner.schedules.scheduleList()).schedules.some(({ id }) => id === schedule.id));
  console.log(
    "Archived and restored one scheduled Workspace, preserving the other run, checkout and Terminal",
  );

  await assert.rejects(
    interrupted.schedules.scheduleDelete(selection),
    (error) => error instanceof BySpaceClientError && error.code === "NOT_CONNECTED",
  );
} finally {
  controller?.close();
  await Promise.all([owner.close(), scoped.close(), interrupted.close()]);
}
assert.equal(getActiveResourcesInfo().includes("Timeout"), false);
