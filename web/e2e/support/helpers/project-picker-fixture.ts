import { randomUUID } from "node:crypto";
import { mkdir, mkdtemp, rm } from "node:fs/promises";
import { homedir } from "node:os";
import path from "node:path";
import type { SeedDaemonConnection } from "./seed-connection";
import { TEMP_CLEANUP_RETRIES, TEMP_CLEANUP_RETRY_DELAY_MS } from "./workspace";

export interface ProjectPickerFixture {
  projectPath: string;
  projectName: string;
  fuzzyQuery: string;
}

interface ProjectPickerFixtureResource {
  fixture: ProjectPickerFixture;
  removeDirectory: () => Promise<void>;
}

export async function createProjectPickerFixture(): Promise<ProjectPickerFixtureResource> {
  const root = await mkdtemp(path.join(homedir(), "byspace-e2e-project-picker-"));
  const nonce = randomUUID().replaceAll("-", "").slice(0, 8);
  const projectPath = path.join(root, "client", "team", `byspace-desktop-fuzzy-target-${nonce}`);
  await mkdir(projectPath, { recursive: true });

  return {
    fixture: {
      projectPath,
      projectName: path.basename(projectPath),
      fuzzyQuery: `bsdfzt${nonce}`,
    },
    removeDirectory: () =>
      rm(root, {
        recursive: true,
        force: true,
        maxRetries: TEMP_CLEANUP_RETRIES,
        retryDelay: TEMP_CLEANUP_RETRY_DELAY_MS,
      }),
  };
}

export async function removeProjectPickerFixture(
  connection: SeedDaemonConnection,
  fixture: ProjectPickerFixture,
  knownProjectId: string | null = null,
): Promise<void> {
  let projectId = knownProjectId;
  if (!projectId) {
    const lookup = await connection.workspaceGit.addProject(fixture.projectPath);
    projectId = lookup.project?.projectId ?? null;
    if (!projectId) {
      throw new Error(lookup.error ?? "Could not resolve project picker fixture for cleanup");
    }
  }
  await connection.workspaceGit.removeProject(projectId);
}
