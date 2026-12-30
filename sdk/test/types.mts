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

// @ts-expect-error Terminal listing needs an explicit Workspace ID.
await client.terminal.list({ cwd: "/checkout" });
// @ts-expect-error A schedule creation needs an explicit target.
await client.schedules.scheduleCreate({
  prompt: "Review",
  cadence: { type: "cron", expression: "0 9 * * 1" },
});
// @ts-expect-error A Workspace archive needs a review revision.
await client.workspace.archiveWorkspace("workspace");
