import { expect, type Page } from "@playwright/test";
import { parseConnectionOfferFromUrl } from "@/protocol/connection-offer";
import type { LocalGoRelay } from "./local-go-relay";
import type { PackagedWebDaemon } from "./packaged-web-daemon";
import { expectRunningAgentChrome } from "./agent-stream";
import { buildCreateAgentPreferences } from "./daemon-registry";

export interface RelayDeploymentMeasurements {
  reconnectToastDelayMs: number;
  reconnectToastVisibleMs: number;
  totalReconnectMs: number;
  relayStartupMs: number;
  streamPausedWhileDisconnected: boolean;
  runningStatePreserved: boolean;
  streamResumedWithoutUserAction: boolean;
}

export async function connectDaemonWebAppOnlyThroughRelay(
  page: Page,
  daemon: PackagedWebDaemon,
): Promise<void> {
  const offerUrl = await daemon.pairingOfferUrl();
  const offer = parseConnectionOfferFromUrl(offerUrl);
  if (!offer || offer.serverId !== daemon.serverId) {
    throw new Error("Pairing command did not return an offer for the isolated daemon");
  }
  const relayConnection = {
    id: `relay:${offer.relay.endpoint}`,
    type: "relay" as const,
    relayEndpoint: offer.relay.endpoint,
    useTls: offer.relay.useTls ?? false,
    daemonPublicKeyB64: offer.daemonPublicKeyB64,
    password: daemon.password,
  };
  const now = new Date().toISOString();
  const host = {
    serverId: offer.serverId,
    label: "Relay deployment host",
    connections: [relayConnection],
    preferredConnectionId: relayConnection.id,
    createdAt: now,
    updatedAt: now,
  };

  const isRelaySocket = (url: URL) => url.host === offer.relay.endpoint;
  await page.routeWebSocket(
    (url) => !isRelaySocket(url),
    async (socket) => {
      await socket.close({ code: 1008, reason: "Only the isolated relay is allowed" });
    },
  );
  await page.addInitScript(
    ({ storedHost, preferences }) => {
      localStorage.setItem("@byspace:e2e", "1");
      localStorage.setItem("@byspace:daemon-registry", JSON.stringify([storedHost]));
      localStorage.setItem("@byspace:create-agent-preferences", JSON.stringify(preferences));
    },
    { storedHost: host, preferences: buildCreateAgentPreferences() },
  );

  await Promise.all([
    page.waitForEvent("websocket", {
      predicate: (socket) => isRelaySocket(new URL(socket.url())),
      timeout: 20_000,
    }),
    page.goto(daemon.origin),
  ]);
  await expect(page.getByTestId("sidebar-settings")).toBeVisible({ timeout: 30_000 });
}

async function latestAssistantText(page: Page): Promise<string> {
  return (await page.getByTestId("assistant-message").last().innerText()).trim();
}

async function waitForAssistantTextToGrow(page: Page, previous: string): Promise<void> {
  await expect.poll(() => latestAssistantText(page), { timeout: 30_000 }).not.toBe(previous);
}

async function expectRunningStatusPreserved(page: Page, agentTitle: string): Promise<void> {
  const tab = page.getByRole("button", { name: agentTitle, exact: true });
  await expect(tab.getByRole("progressbar", { name: "Agent running" })).toBeVisible();
}

export async function measureRelayRestartDuringStream(input: {
  page: Page;
  relay: LocalGoRelay;
  agentTitle: string;
}): Promise<RelayDeploymentMeasurements> {
  const { page, relay, agentTitle } = input;
  const toast = page.getByTestId("agent-reconnecting-toast");
  const beforeOutage = await latestAssistantText(page);
  await waitForAssistantTextToGrow(page, beforeOutage);

  const outageStartedAt = performance.now();
  const toastVisibleAtPromise = toast
    .waitFor({ state: "visible", timeout: 30_000 })
    .then(() => performance.now());
  await relay.stop();
  const toastVisibleAt = await toastVisibleAtPromise;

  await expectRunningStatusPreserved(page, agentTitle);
  await page.waitForTimeout(750);
  const disconnectedText = await latestAssistantText(page);
  await page.waitForTimeout(1_000);
  const streamPausedWhileDisconnected = (await latestAssistantText(page)) === disconnectedText;
  expect(streamPausedWhileDisconnected).toBe(true);

  const relayStartAt = performance.now();
  await relay.start();
  const relayReadyAt = performance.now();
  await toast.waitFor({ state: "hidden", timeout: 30_000 });
  const reconnectedAt = performance.now();

  await expectRunningAgentChrome(page, agentTitle);
  await waitForAssistantTextToGrow(page, disconnectedText);

  return {
    reconnectToastDelayMs: Math.round(toastVisibleAt - outageStartedAt),
    reconnectToastVisibleMs: Math.round(reconnectedAt - toastVisibleAt),
    totalReconnectMs: Math.round(reconnectedAt - outageStartedAt),
    relayStartupMs: Math.round(relayReadyAt - relayStartAt),
    streamPausedWhileDisconnected,
    runningStatePreserved: true,
    streamResumedWithoutUserAction: true,
  };
}
