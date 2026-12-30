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
