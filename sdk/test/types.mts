import { createBySpaceClient } from "@bytetrue/sdk";

const client = createBySpaceClient({ url: "ws://fixture.invalid/ws" });
const status = await client.getDaemonStatus({ timeout: 5000 });
const id: string = status.serverId;
const pid: number = status.pid;
void [id, pid];
// @ts-expect-error The request timeout is numeric.
await client.getDaemonStatus({ timeout: "5000" });
// @ts-expect-error The result PID is numeric.
const invalid: string = status.pid;
void invalid;
const agent = await client.agent.create({ provider: "pi", cwd: "/tmp/example", workspaceId: "ws" });
const scoped = { provider: "pi", cwd: "/tmp/example", workspaceId: "ws" };
await client.agent.create({ ...scoped, toolPolicy: { execution: "none" } });
await client.agent.create({ ...scoped, toolPolicy: { execution: "read-only" } });
// @ts-expect-error No provider supports both constraints together.
await client.agent.create({ ...scoped, toolPolicy: { execution: "none" }, outputSchema: {} });
// @ts-expect-error Permission preapproval is not an execution restriction.
await client.agent.create({ ...scoped, toolPolicy: { preapproved: [] } });
const same = await client.agent.get(agent.id);
const workspace: string | undefined = same?.workspaceId;
void workspace;
// @ts-expect-error Creation requires explicit Workspace ownership.
await client.agent.create({ provider: "pi", cwd: "/tmp/example" });
const structured = await client.agent.create({
  provider: "codex",
  workspaceId: "ws",
  cwd: "/tmp/example",
  initialPrompt: "Return JSON",
  outputSchema: { type: "object" },
});
const controller = new AbortController();
const result = await client.agent.wait(structured.id, { signal: controller.signal });
const reply: string | null = result.lastMessage;
void reply;
const { entries } = await client.agent.sessions({ cwd: "/tmp/example", providers: ["pi"] });
await client.agent.import({ ...entries[0], workspaceId: "ws" });
await client.agent.send(agent.id, "guide", { messageId: "stable", activeTurnBehavior: "steer" });
// @ts-expect-error A recoverable send needs a caller-owned ID.
await client.agent.send(agent.id, "guide");
const receipt = await client.agent.receipt(agent.id, "stable");
const state: "unknown" | "pending" | "accepted" = receipt.status;
void state;
await client.agent.interrupt(agent.id);
const page = await client.agent.timeline(agent.id, { limit: 1 });
if (page.endCursor) {
  const subscription = client.agent.follow(
    agent.id,
    page.endCursor,
    (update) => console.log(update.entries),
    console.error,
  );
  await subscription.ready;
  subscription.dispose();
}

// @ts-expect-error Terminal listing needs an explicit Workspace ID.
await client.terminal.list({ cwd: "/checkout" });
// @ts-expect-error A schedule creation needs an explicit target.
await client.schedules.scheduleCreate({
  prompt: "Review",
  cadence: { type: "cron", expression: "0 9 * * 1" },
});
// @ts-expect-error A Workspace archive needs a review revision.
await client.workspace.archiveWorkspace("workspace");
// @ts-expect-error Blind edits must not overwrite another client's changes.
await client.schedules.scheduleUpdate({ id: "schedule", name: "Blind edit" });

const routed = createBySpaceClient({ origin: client, serverId: "south" });
const config = await routed.config.get();
const providerId: string | undefined = config.providers[0]?.id;
const release = routed.providers.subscribe((catalog) => {
  const status: string | undefined = catalog.entries[0]?.status;
  void status;
});
release();
const report = (await routed.usage.list()).providers[0];
const used: number | null | undefined = report?.windows[0]?.usedPct;
void [providerId, used];
// @ts-expect-error Routed clients require an exact destination Host ID.
createBySpaceClient({ origin: client });
// @ts-expect-error A rename requires the observed revision.
await routed.config.renameProvider({ serverId: "south", provider: "shared", label: "new" });
// @ts-expect-error Environment values are outside the public config projection.
void config.providers[0]?.env;
