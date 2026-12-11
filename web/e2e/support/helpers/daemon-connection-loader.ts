import { randomUUID } from "node:crypto";
import { readFileSync } from "node:fs";
import path from "node:path";
import { DaemonConnection } from "@/daemon/daemon-connection";
import { getE2EDaemonPort } from "./daemon-port";
import { createNodeWebSocketFactory, type NodeWebSocketFactory } from "./node-ws-factory";

export async function loadDaemonConnectionConstructor<
  ConnectionConfig,
  ConnectionInstance,
>(): Promise<new (config: ConnectionConfig) => ConnectionInstance> {
  return DaemonConnection as unknown as new (config: ConnectionConfig) => ConnectionInstance;
}

interface E2EDaemonConnectionConfig {
  url: string;
  connectionId: string;
  appVersion?: string;
  password?: string;
  webSocketFactory?: NodeWebSocketFactory;
}

function resolveDaemonWsUrl(port?: number): string {
  return `ws://127.0.0.1:${port ?? getE2EDaemonPort()}/ws`;
}

export interface ConnectToDaemonOptions {
  connectionIdPrefix: string;
  appVersion?: string;
  port?: number;
  /** Daemon password, for daemons started with auth enabled. */
  password?: string;
}

/**
 * Connects an in-test daemon connection over the isolated E2E daemon's WebSocket.
 * The port-6767 guard keeps tests off the developer daemon. Each helper passes
 * its own typed connection interface as the generic.
 */
export async function connectToDaemon<ConnectionInstance extends { connect(): Promise<void> }>(
  options: ConnectToDaemonOptions,
): Promise<ConnectionInstance> {
  const ConnectionCtor = await loadDaemonConnectionConstructor<
    E2EDaemonConnectionConfig,
    ConnectionInstance
  >();
  const connection = new ConnectionCtor({
    url: resolveDaemonWsUrl(options.port),
    connectionId: `${options.connectionIdPrefix}-${randomUUID()}`,
    appVersion: options.appVersion ?? loadAppVersion(),
    ...(options.password ? { password: options.password } : {}),
    webSocketFactory: createNodeWebSocketFactory(),
  });
  await connection.connect();
  return connection;
}

function loadAppVersion(): string {
  const packageJsonPath = path.resolve(import.meta.dirname, "../../../package.json");
  const packageJson = JSON.parse(readFileSync(packageJsonPath, "utf8")) as { version?: unknown };
  if (typeof packageJson.version !== "string" || packageJson.version.length === 0) {
    throw new Error(`Missing app version in ${packageJsonPath}`);
  }
  return packageJson.version;
}
