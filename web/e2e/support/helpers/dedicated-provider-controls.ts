import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { test as base, expect, type Page } from "../fixtures";
import { gotoAppShell, openSettings } from "./app";
import { openAddProviderArea, openSettingsHost, openSettingsHostSection } from "./settings";
import { getServerId } from "./server-id";
import { daemonWsRoutePattern } from "./daemon-port";
import { connectToDaemon } from "./daemon-connection-loader";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import {
  bindDedicatedProvider,
  dedicatedFiles,
  isRecord,
  providerLabels,
  type Provider,
} from "./dedicated-provider-command";

export { providerLabels, type Provider } from "./dedicated-provider-command";

export const dedicatedTest = base.extend({
  e2eDaemonEnvironment: [
    async ({ e2eForkProviders }, provide) => {
      if (e2eForkProviders.length !== 0)
        throw new Error("Dedicated peers cannot inherit providers");
      for (const key of [
        "E2E_FORK_BYSPACE_HOME_FROM",
        "E2E_BYSPACE_HOME",
        "BYSPACE_TERMINAL_TRANSPORT",
      ]) {
        if (process.env[key]) throw new Error(`Dedicated peers require ${key} to be unset`);
      }
      // Resolve real executable/script files before the worker writes any daemon configuration.
      dedicatedFiles("copilot");
      dedicatedFiles("omp");
      const home = await mkdtemp(path.join(tmpdir(), "byspace-dedicated-peers-"));
      try {
        await provide({
          HOME: home,
          USERPROFILE: home,
          XDG_CONFIG_HOME: home,
          XDG_DATA_HOME: home,
          APPDATA: home,
          LOCALAPPDATA: home,
          GH_CONFIG_DIR: home,
          NODE_OPTIONS: "",
          NODE_PATH: "",
        });
      } finally {
        await rm(home, { recursive: true, force: true });
      }
    },
    { scope: "worker" },
  ],
});

export async function addProvider(
  page: Page,
  provider: Provider,
  scenario = "success",
): Promise<void> {
  // Fail before navigation/configuration if either fixture file is absent or not executable/readable.
  dedicatedFiles(provider);
  let saved: Record<string, unknown> | null = null;
  let failure: Error | null = null;
  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((raw) => {
      try {
        const envelope: unknown = JSON.parse(raw.toString());
        if (!isRecord(envelope)) throw new Error("Invalid daemon frame");
        // Handshake and other transport control frames are top-level, not session envelopes.
        if (envelope.type !== "session") {
          server.send(raw);
          return;
        }
        if (!isRecord(envelope.message)) throw new Error("Invalid daemon envelope");
        const message = envelope.message;
        if (message.type !== "set_daemon_config_request" || saved !== null) {
          server.send(raw);
          return;
        }
        if (!isRecord(message.config)) throw new Error("Invalid daemon config write");
        // Profile and other settings writes are independent of the provider-add write.
        if (!("providers" in message.config)) {
          server.send(raw);
          return;
        }
        if (
          !isRecord(message.config.providers) ||
          Object.keys(message.config.providers).length !== 1
        ) {
          throw new Error("Unexpected dedicated provider config write");
        }
        const bound = bindDedicatedProvider({
          provider,
          preset: message.config.providers[provider],
          scenario,
        });
        message.config.providers[provider] = bound;
        saved = bound;
        server.send(JSON.stringify(envelope));
      } catch (error) {
        failure = error instanceof Error ? error : new Error(String(error));
        void ws.close({ code: 1008, reason: "Invalid controlled-provider config" });
      }
    });
    server.onMessage((raw) => ws.send(raw));
  });
  await gotoAppShell(page);
  await openSettings(page);
  await openSettingsHost(page, getServerId());
  await openSettingsHostSection(page, getServerId(), "providers");
  await openAddProviderArea(page);
  await page.getByRole("textbox", { name: "Search providers" }).fill(providerLabels[provider]);
  await page.getByRole("button", { name: `Add ${providerLabels[provider]}`, exact: true }).click();
  await expect
    .poll(() => {
      if (failure) throw failure;
      return saved !== null;
    })
    .toBe(true);
  const connection = await connectToDaemon<DaemonConnection>({
    connectionIdPrefix: "dedicated-verify",
  });
  try {
    await expect
      .poll(async () => (await connection.getDaemonConfig()).config.providers?.[provider])
      .toEqual(saved);
  } finally {
    await connection.close();
  }
  await expect(
    page.getByRole("button", { name: `Remove ${providerLabels[provider]}`, exact: true }),
  ).toBeVisible({ timeout: 30_000 });
}
