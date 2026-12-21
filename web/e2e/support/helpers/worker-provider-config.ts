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

export async function configureWorkerProviders(home: string, isolate = true): Promise<void> {
  if (!isolate) return;
  const configPath = path.join(home, "config.json");
  const config: WorkerDaemonConfig = existsSync(configPath)
    ? JSON.parse(await readFile(configPath, "utf8"))
    : { version: 1 };
  await writeFile(configPath, `${JSON.stringify(isolateWorkerProviders(config, home), null, 2)}\n`);
}

/** Ordinary workers must not discover native providers installed on the host. */
export function isolateWorkerProviders(
  config: WorkerDaemonConfig,
  home: string,
): WorkerDaemonConfig {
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
