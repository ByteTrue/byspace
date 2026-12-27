import { randomUUID } from "node:crypto";
import { mkdir, mkdtemp, readdir, readFile, rm, writeFile } from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import { expect, type Page } from "@playwright/test";
import type {
  AgentClient,
  DaemonConnection as InternalDaemonConnection,
} from "@/daemon/daemon-connection";
import type { AgentSkillSelection, AgentSkillTargets } from "@/protocol/messages";
import { buildOpenProjectRoute } from "@/utils/host-routes";
import { gotoAppShell, openSettings } from "./app";
import { connectToDaemon } from "./daemon-connection-loader";
import { startIsolatedHostDaemon, type IsolatedHostDaemon } from "./isolated-host-daemon";
import {
  addDirectHostFromSettings,
  goBackInSettings,
  openCompactSettings,
  openHostSection,
  selectSettingsHost,
} from "./settings";
import { onceConfirm, type ConfirmPrompt } from "./confirm-dialog";

type AgentSkillsConnection = Pick<InternalDaemonConnection, "close" | "connect"> & {
  agent: Pick<AgentClient, "getAgentSkillsStatus" | "saveAgentSkillsSelection">;
};

export type SkillTargetName = "agents" | "claude";

/** Every agent home the daemon can write, which is what these specs assume. */
const EVERY_INSTALL_TARGET: AgentSkillTargets = ["agents", "claude"];

export interface AgentSkillsSandbox {
  available: string[];
  connection: AgentSkillsConnection;
  daemon: IsolatedHostDaemon;
  home: string;
  targets: Record<SkillTargetName, string>;
  blockAgentsDirectory(): Promise<void>;
  unblockAgentsDirectory(): Promise<void>;
  close(): Promise<void>;
  getStatus(): ReturnType<AgentSkillsConnection["agent"]["getAgentSkillsStatus"]>;
  install(selection: AgentSkillSelection): Promise<void>;
  keepSkillOnlyIn(skill: string, target: SkillTargetName): Promise<void>;
  placeSkillOnDisk(
    skill: string,
    target: SkillTargetName,
    files?: Record<string, string>,
  ): Promise<void>;
}

export async function startAgentSkillsSandbox(): Promise<AgentSkillsSandbox> {
  const root = await mkdtemp(path.join(os.tmpdir(), "byspace-agent-skills-e2e-"));
  const home = path.join(root, "home");
  await mkdir(home, { recursive: true });
  const daemon = await startIsolatedHostDaemon(`agent-skills-${randomUUID()}`, {
    environment: {
      HOME: home,
      // Windows resolves os.UserHomeDir from USERPROFILE, not HOME; without it a skill
      // install in this sandbox lands in the developer's real ~/.agents/skills.
      USERPROFILE: home,
      NODE_ENV: "development",
      CLAUDE_CONFIG_DIR: path.join(root, "ignored-claude-config"),
      CODEX_HOME: path.join(root, "ignored-codex-home"),
    },
  });
  const connection = await connectToDaemon<AgentSkillsConnection>({
    connectionIdPrefix: "app-e2e-agent-skills",
    port: daemon.port,
  });
  const available = (await connection.agent.getAgentSkillsStatus()).available;
  const targets = {
    agents: path.join(home, ".agents", "skills"),
    claude: path.join(home, ".claude", "skills"),
  };

  return {
    available,
    connection,
    daemon,
    home,
    targets,
    blockAgentsDirectory: async () => {
      // A fresh host installs nothing, so `.agents/skills` may not exist yet; remove whatever is
      // there before replacing it with a file.
      await rm(targets.agents, { recursive: true, force: true });
      await mkdir(path.dirname(targets.agents), { recursive: true });
      await writeFile(targets.agents, "not a directory", "utf8");
    },
    unblockAgentsDirectory: async () => {
      await rm(targets.agents, { force: true });
      await mkdir(targets.agents, { recursive: true });
    },
    install: async (selection) => {
      const result = await connection.agent.saveAgentSkillsSelection(
        selection,
        EVERY_INSTALL_TARGET,
      );
      if (result.confirmationRequired) {
        throw new Error(`Unexpected removal confirmation: ${result.confirmationRequired.removals}`);
      }
    },
    keepSkillOnlyIn: async (skill, target) => {
      for (const [name, directory] of Object.entries(targets)) {
        if (name === target) continue;
        await rm(path.join(directory, skill), { recursive: true, force: true });
      }
    },
    placeSkillOnDisk: async (skill, target, files = { "SKILL.md": `# ${skill}\n` }) => {
      const directory = path.join(targets[target], skill);
      for (const [relativePath, contents] of Object.entries(files)) {
        const file = path.join(directory, relativePath);
        await mkdir(path.dirname(file), { recursive: true });
        await writeFile(file, contents, "utf8");
      }
    },
    close: async () => {
      await connection.close().catch(() => undefined);
      await daemon.close().catch(() => undefined);
      await rm(root, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 });
    },
    getStatus: async () => {
      try {
        return await connection.agent.getAgentSkillsStatus();
      } catch {
        await connection.connect();
        return connection.agent.getAgentSkillsStatus();
      }
    },
  };
}

export async function openAgentSkillsSettings(
  page: Page,
  sandbox: AgentSkillsSandbox,
  options: { compact?: boolean } = {},
): Promise<void> {
  await gotoAppShell(page);
  if (options.compact) {
    await openCompactSettings(page, buildOpenProjectRoute());
  } else {
    await openSettings(page);
  }
  await addDirectHostFromSettings(page, {
    host: "127.0.0.1",
    port: sandbox.daemon.port,
  });
  if (options.compact) {
    await goBackInSettings(page);
    await goBackInSettings(page);
  }
  await selectSettingsHost(page, sandbox.daemon.serverId);
  await openHostSection(page, sandbox.daemon.serverId, "tools");
  await expect(page.getByTestId("host-agent-skills-card")).toBeVisible();
}

export async function openSkillSelection(page: Page): Promise<void> {
  await page.getByRole("button", { name: "Choose skills", exact: true }).click();
  await expectSkillSelectionOpen(page);
}

export async function expectSkillSelectionOpen(page: Page): Promise<void> {
  await expect(page.getByRole("switch", { name: "All skills", exact: true })).toBeVisible();
}

export async function chooseCustomSkills(page: Page, selected: string[]): Promise<void> {
  // The sheet opens from three states: "All skills" (an existing all-selection),
  // a partial custom one, or nothing at all (a host that never chose). Set every
  // row to the wanted state instead of assuming a starting point.
  const all = page.getByRole("switch", { name: "All skills", exact: true });
  if (await all.isChecked()) await all.click();
  const keep = new Set(selected);
  for (const name of await listSkillChoices(page)) {
    const checkbox = page.getByRole("checkbox", { name, exact: true });
    if ((await checkbox.isChecked()) !== keep.has(name)) await checkbox.click();
  }
  await expectSkillChoices(page, selected);
}

/** Install-location rows are named by the directory they write, like the UI. */
export const SKILL_TARGET_DIRS: Record<SkillTargetName, string> = {
  agents: "~/.agents/skills",
  claude: "~/.claude/skills",
};

export async function toggleInstallTarget(page: Page, target: SkillTargetName): Promise<void> {
  await page.getByRole("checkbox", { name: SKILL_TARGET_DIRS[target], exact: true }).click();
}

export async function chooseAllSkills(page: Page): Promise<void> {
  const all = page.getByRole("switch", { name: "All skills", exact: true });
  await expect(all).not.toBeChecked();
  await all.click();
  await expect(all).toBeChecked();
}

export async function saveSkillSelection(page: Page): Promise<void> {
  // The footer button installs on a first run and saves afterwards, so the
  // testID is what names it.
  await page.getByTestId("skill-selection-save").click();
}

export async function cancelSkillSelection(page: Page): Promise<void> {
  await page.getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(page.getByRole("switch", { name: "All skills", exact: true })).toHaveCount(0);
}

export async function toggleSkill(page: Page, name: string): Promise<void> {
  await page.getByRole("checkbox", { name, exact: true }).click();
}

export function answerNextRemovalWarning(
  page: Page,
  answer: "accept" | "dismiss",
): Promise<ConfirmPrompt> {
  return new Promise((resolve) => {
    void onceConfirm(page, async (dialog) => {
      await (answer === "accept" ? dialog.accept() : dialog.dismiss());
      resolve(dialog);
    });
  });
}

export async function expectInstalledSkills(
  sandbox: AgentSkillsSandbox,
  expected: string[],
): Promise<void> {
  for (const target of Object.keys(sandbox.targets) as SkillTargetName[]) {
    await expectInstalledIn(sandbox, target, expected);
  }
}

export async function expectInstalledIn(
  sandbox: AgentSkillsSandbox,
  target: SkillTargetName,
  expected: string[],
): Promise<void> {
  await expect
    .poll(() => readInstalledSkills(sandbox.targets[target]))
    .toEqual([...expected].sort());
}

export async function expectSavedTargets(
  sandbox: AgentSkillsSandbox,
  expected: SkillTargetName[],
): Promise<void> {
  await expect.poll(async () => (await sandbox.getStatus()).targets?.selected).toEqual(expected);
}

export async function expectSavedSelection(
  sandbox: AgentSkillsSandbox,
  expected: AgentSkillSelection,
): Promise<void> {
  await expect.poll(async () => (await sandbox.getStatus()).selection).toEqual(expected);
}

export async function expectSkillFile(
  sandbox: AgentSkillsSandbox,
  target: SkillTargetName,
  skill: string,
  relativePath: string,
): Promise<void> {
  await expect
    .poll(() => readFile(path.join(sandbox.targets[target], skill, relativePath), "utf8"))
    .not.toBe("");
}

export async function expectSkillChoices(page: Page, selected: string[]): Promise<void> {
  const expected = new Set(selected);
  for (const name of await listSkillChoices(page)) {
    await expect(page.getByRole("checkbox", { name, exact: true })).toBeChecked({
      checked: expected.has(name),
    });
  }
}

async function listSkillChoices(page: Page): Promise<string[]> {
  // Scoped to the skill list: the install-location rows are checkboxes too.
  return page
    .getByTestId("skill-selection-list-card")
    .getByRole("checkbox")
    .evaluateAll((elements) =>
      elements
        .map((element) => element.getAttribute("aria-label") ?? "")
        .filter((name) => name.length > 0),
    );
}

async function readInstalledSkills(directory: string): Promise<string[]> {
  const entries = await readdir(directory, { withFileTypes: true }).catch(() => []);
  return entries
    .filter((entry) => entry.isDirectory())
    .map((entry) => entry.name)
    .sort();
}
