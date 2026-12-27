import { mkdir, rename, rm, rmdir, writeFile } from "node:fs/promises";
import { expect } from "@playwright/test";
import path from "node:path";
import type { SeedDaemonConnection } from "./seed-connection";

export interface BrokenAgentRecordWrite {
  repair(): Promise<void>;
}

function projectDirNameFromCwd(cwd: string): string {
  const trimmed = cwd.replace(/[\\/]+$/u, "");
  if (!trimmed) {
    return "root";
  }
  const parts = trimmed.split(/[/\\:]+/u).filter(Boolean);
  return parts.length === 0 ? "root" : parts.join("-");
}

export async function breakAgentRecordWrite(input: {
  home: string;
  cwd: string;
  agentId: string;
}): Promise<BrokenAgentRecordWrite> {
  const projectDir = path.join(input.home, "agents", projectDirNameFromCwd(input.cwd));
  const recordPath = path.join(projectDir, `${input.agentId}.json`);
  const relocatedRecordPath = path.join(input.home, "agents", `${input.agentId}.json`);
  await rename(recordPath, relocatedRecordPath);
  await rmdir(projectDir);
  await writeFile(projectDir, "blocked", "utf8");
  let repaired = false;
  return {
    async repair() {
      if (repaired) {
        return;
      }
      repaired = true;
      await rm(projectDir, { force: true });
      await mkdir(projectDir, { recursive: true });
      await rename(relocatedRecordPath, recordPath);
    },
  };
}

export function requireTestHome(): string {
  const home = process.env.E2E_BYSPACE_HOME;
  if (!home) {
    throw new Error("E2E_BYSPACE_HOME is not set - expected from the Playwright worker fixture.");
  }
  return home;
}

export interface ArchiveFailureConnection {
  agent: Pick<SeedDaemonConnection["agent"], "fetchAgent">;
}

export async function fetchArchivedAt(
  connection: ArchiveFailureConnection,
  agentId: string,
): Promise<string | null> {
  const result = await connection.agent.fetchAgent({ agentId });
  return result?.agent.archivedAt ?? null;
}

export async function expectArchivedAtOrAfter(
  connection: ArchiveFailureConnection,
  agentId: string,
  earliest: number,
): Promise<void> {
  let archivedAtMs = Number.NaN;
  await expect
    .poll(
      async () => {
        const archivedAt = await fetchArchivedAt(connection, agentId);
        archivedAtMs = archivedAt === null ? Number.NaN : Date.parse(archivedAt);
        return archivedAtMs;
      },
      { timeout: 30_000 },
    )
    .toBeGreaterThanOrEqual(earliest);
  expect(Number.isNaN(archivedAtMs)).toBe(false);
  expect(archivedAtMs).toBeLessThanOrEqual(Date.now());
}
