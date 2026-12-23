import { existsSync } from "node:fs";
import { readFile, writeFile } from "node:fs/promises";
import path from "node:path";

export interface WorkerDaemonConfig {
  agents?: {
    providers?: Record<string, Record<string, unknown>>;
    [key: string]: unknown;
  };
  [key: string]: unknown;
}

class WorkerProviderCommandError extends Error {
  constructor(
    readonly provider: string,
    readonly index: number | null,
  ) {
    const field = index === null ? "command" : `command[${index}]`;
    super(`providers.${provider}.${field}: expected a non-empty string without NUL`);
    this.name = "WorkerProviderCommandError";
  }
}

function isConfigRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function validateProviderCommands(raw: unknown): void {
  if (raw === undefined || raw === null) return;
  if (!isConfigRecord(raw)) throw new TypeError("providers: expected an object");
  for (const [provider, entry] of Object.entries(raw)) {
    if (!isConfigRecord(entry)) throw new TypeError(`providers.${provider}: expected an object`);
    const command = entry.command;
    if (command === undefined || command === null) continue;
    const argv: unknown[] = Array.isArray(command) ? command : [command];
    if (argv.length === 0) throw new WorkerProviderCommandError(provider, null);
    for (const [index, argument] of argv.entries()) {
      if (typeof argument !== "string" || argument.trim() === "" || argument.includes("\0")) {
        throw new WorkerProviderCommandError(provider, index);
      }
    }
  }
}

export function validateWorkerProviderCommands(config: WorkerDaemonConfig): void {
  validateProviderCommands(config.providers);
  validateProviderCommands(config.agents?.providers);
  if (isConfigRecord(config.daemon)) {
    validateProviderCommands(config.daemon.providers);
    if (isConfigRecord(config.daemon.agents)) {
      validateProviderCommands(config.daemon.agents.providers);
    }
  }
}

export async function writeWorkerDaemonConfig(
  home: string,
  config: WorkerDaemonConfig,
): Promise<void> {
  validateWorkerProviderCommands(config);
  await writeFile(path.join(home, "config.json"), `${JSON.stringify(config, null, 2)}\n`);
}

export async function configureWorkerProviders(home: string, isolate = true): Promise<void> {
  const configPath = path.join(home, "config.json");
  const config: WorkerDaemonConfig = existsSync(configPath)
    ? JSON.parse(await readFile(configPath, "utf8"))
    : { version: 1 };
  validateWorkerProviderCommands(config);
  if (!isolate) return;
  await writeWorkerDaemonConfig(home, isolateWorkerProviders(config, home));
}

/** Ordinary workers must not discover native providers installed on the host. */
export function isolateWorkerProviders(
  config: WorkerDaemonConfig,
  home: string,
): WorkerDaemonConfig {
  validateWorkerProviderCommands(config);
  const providers: Record<string, Record<string, unknown>> = {};
  for (const id of ["claude", "codex", "opencode", "pi"]) {
    providers[id] = {
      enabled: false,
      command: [path.join(home, "uninstalled-providers", id)],
    };
  }
  return {
    ...config,
    agents: {
      ...config.agents,
      providers: { ...providers, ...config.agents?.providers },
    },
  };
}
