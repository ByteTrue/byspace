import { randomUUID } from "node:crypto";
import { readFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { getE2EDaemonPort } from "./daemon-port";
import { createNodeWebSocketFactory, type NodeWebSocketFactory } from "./node-ws-factory";

export async function loadDaemonClientConstructor<ClientConfig, ClientInstance>(): Promise<
  new (config: ClientConfig) => ClientInstance
> {
  const { UpstreamFixtureClient } = await import("./upstream-fixture-client");
  return UpstreamFixtureClient as unknown as new (config: ClientConfig) => ClientInstance;
}

interface E2EDaemonClientConfig {
  url: string;
  clientId: string;
  clientType: "cli";
  appVersion?: string;
  webSocketFactory?: NodeWebSocketFactory;
  capabilities?: Record<string, unknown>;
}

function resolveDaemonWsUrl(port?: number): string {
  const isolatedPort = port ?? Number(getE2EDaemonPort());
  if (
    !Number.isInteger(isolatedPort) ||
    isolatedPort < 1 ||
    isolatedPort > 65535 ||
    isolatedPort === 6767 ||
    isolatedPort === 6867
  ) {
    throw new Error("Use an isolated, non-default TCP port for upstream fixtures.");
  }
  return `ws://127.0.0.1:${isolatedPort}/ws`;
}

export interface ConnectDaemonClientOptions {
  clientIdPrefix: string;
  appVersion?: string;
  port?: number;
  capabilities?: Record<string, unknown>;
}

/**
 * Connects an in-test daemon client over the isolated E2E daemon's WebSocket.
 * The port-6767 guard keeps tests off the developer daemon. Each helper passes
 * its own typed client interface as the generic.
 */
export async function connectDaemonClient<ClientInstance extends { connect(): Promise<void> }>(
  options: ConnectDaemonClientOptions,
): Promise<ClientInstance> {
  const DaemonClient = await loadDaemonClientConstructor<E2EDaemonClientConfig, ClientInstance>();
  const client = new DaemonClient({
    url: resolveDaemonWsUrl(options.port),
    clientId: `${options.clientIdPrefix}-${randomUUID()}`,
    clientType: "cli",
    appVersion: options.appVersion ?? loadAppVersion(),
    webSocketFactory: createNodeWebSocketFactory(),
    capabilities: options.capabilities,
  });
  await client.connect();
  return client;
}

function loadAppVersion(): string {
  const packageJsonPath = path.resolve(__dirname, "../../../package.json");
  const packageJson = JSON.parse(readFileSync(packageJsonPath, "utf8")) as { version?: unknown };
  if (typeof packageJson.version !== "string" || packageJson.version.length === 0) {
    throw new Error(`Missing app version in ${packageJsonPath}`);
  }
  return packageJson.version;
}

export async function loadProtocolSchemas(): Promise<typeof import("@getpaseo/protocol/messages")> {
  const moduleUrl = pathToFileURL(
    path.resolve(__dirname, "../../../../../packages/protocol/dist/messages.js"),
  ).href;
  return import(moduleUrl);
}
