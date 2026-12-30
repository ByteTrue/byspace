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
