import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { expect, type Locator, type Page } from "@playwright/test";
import type { AgentProfile } from "@/protocol/messages";
import { buildSettingsHostSectionRoute } from "@/utils/host-routes";
import { gotoAppShell, openSettings } from "./app";
import { connectToDaemon } from "./daemon-connection-loader";
import { getServerId } from "./server-id";
import { expectAppRoute } from "./route-assertions";
import { openSettingsHost } from "./settings";
import { waitForConfirm } from "./confirm-dialog";

// ─── Daemon-side seeding ───────────────────────────────────────────────────

interface AgentProfilesDaemonConnection {
  connect(): Promise<void>;
  close(): Promise<void>;
  getDaemonConfig(): Promise<{ config: { agentProfiles?: AgentProfile[] } }>;
  patchDaemonConfig(config: {
    agentProfiles?: AgentProfile[];
    providers?: Record<string, Record<string, unknown>>;
    removeProviders?: string[];
  }): Promise<unknown>;
}

export interface HostSeed {
  /** Puts the host's config back the way the test found it and drops the connection. */
  restore(): Promise<void>;
}

async function connectAgentProfilesConnection(): Promise<AgentProfilesDaemonConnection> {
  return connectToDaemon<AgentProfilesDaemonConnection>({
    connectionIdPrefix: "agent-profiles-e2e",
  });
}

/**
 * Writes profiles into host config directly. Journeys that are *about* the
 * settings UI create theirs through it; every other journey starts from a host
 * that already has them.
 */
export async function seedAgentProfiles(profiles: AgentProfile[]): Promise<HostSeed> {
  const connection = await connectAgentProfilesConnection();
  const previous = (await connection.getDaemonConfig()).config.agentProfiles ?? [];
  await connection.patchDaemonConfig({ agentProfiles: profiles });
  return {
    async restore() {
      await connection.patchDaemonConfig({ agentProfiles: previous }).catch(() => undefined);
      await connection.close().catch(() => undefined);
    },
  };
}

export async function expectHostAgentProfiles(expected: AgentProfile[]): Promise<void> {
  const connection = await connectAgentProfilesConnection();
  try {
    await expect
      .poll(async () => (await connection.getDaemonConfig()).config.agentProfiles ?? [], {
        timeout: 30_000,
      })
      .toEqual(expected);
  } finally {
    await connection.close().catch(() => undefined);
  }
}

export interface SeededProviderModel {
  id: string;
  label: string;
  description: string;
}

/**
 * Registers a second provider that reports a fixed catalog. The E2E daemon has
 * exactly one provider with models (`mock`), so nothing cross-provider can be
 * proven without one more.
 *
 * `extends: "mock"` is rejected by the config validator. Claude-derived
 * replacement catalogs have static modes and skip native discovery. The absolute
 * Node command is only an availability marker; launching it would fail discovery.
 * Dynamic-mode providers must pass a deterministic native peer as `command`.
 * Keep Claude's settings directory isolated even while fingerprinting the catalog.
 */
export async function seedModelProvider(input: {
  id: string;
  label: string;
  models: SeededProviderModel[];
  extends?: "claude" | "pi";
  command?: string[];
}): Promise<HostSeed> {
  const connection = await connectAgentProfilesConnection();
  const configDir = await mkdtemp(path.join(tmpdir(), "byspace-model-provider-"));
  await connection.patchDaemonConfig({
    providers: {
      [input.id]: {
        extends: input.extends ?? "claude",
        label: input.label,
        description: `${input.label} test provider`,
        enabled: true,
        command: input.command ?? [process.execPath],
        env: { CLAUDE_CONFIG_DIR: configDir },
        models: input.models,
      },
    },
  });
  return {
    async restore() {
      try {
        await connection.patchDaemonConfig({ removeProviders: [input.id] });
      } finally {
        await Promise.all([connection.close(), rm(configDir, { recursive: true, force: true })]);
      }
    },
  };
}

// ─── Settings: navigation ──────────────────────────────────────────────────

/** Reach agent profiles through the same visible Settings path a person uses. */
export async function openAgentProfileSettings(page: Page): Promise<void> {
  const serverId = getServerId();
  await gotoAppShell(page);
  await openSettings(page);
  await openSettingsHost(page, serverId);
  await page.getByRole("button", { name: "Agent profiles", exact: true }).click();
  await expectAppRoute(page, buildSettingsHostSectionRoute(serverId, "agent-profiles"));
  await expect(page.getByTestId("agent-profiles-card")).toBeVisible({ timeout: 30_000 });
}

export async function expectNoAgentProfiles(page: Page): Promise<void> {
  const card = page.getByTestId("agent-profiles-card");
  await expect(card.getByTestId("agent-profiles-empty")).toBeVisible();
  await expect(card.getByRole("button", { name: "New profile", exact: true })).toBeVisible();
}

// ─── Settings: the profile list ────────────────────────────────────────────

export function agentProfileRow(page: Page, name: string): Locator {
  return page
    .locator('[data-testid^="agent-profile-row-"]')
    .filter({ has: page.getByText(name, { exact: true }) });
}

export async function expectAgentProfile(
  page: Page,
  expected: { name: string; tags: string[]; notes?: string },
): Promise<void> {
  const row = agentProfileRow(page, expected.name);
  await expect(row).toBeVisible({ timeout: 30_000 });
  // Wide layouts split profile, model, and defaults into separate table cells.
  for (const tag of expected.tags) {
    await expect(row).toContainText(tag);
  }
  if (expected.notes !== undefined) {
    await expect(row).toContainText(expected.notes);
  }
}

export async function expectAgentProfileTagsGone(
  page: Page,
  input: { name: string; tags: string[] },
): Promise<void> {
  const row = agentProfileRow(page, input.name);
  for (const tag of input.tags) {
    await expect(row.getByText(tag, { exact: true })).toHaveCount(0);
  }
}

/** Order is what the user sees, so it is measured on screen rather than in the DOM. */
export async function expectAgentProfileOrder(page: Page, names: string[]): Promise<void> {
  await expect
    .poll(
      async () => {
        const measured = await Promise.all(
          names.map(async (name) => ({ name, top: await boxTop(agentProfileRow(page, name)) })),
        );
        return measured.sort((a, b) => a.top - b.top).map((entry) => entry.name);
      },
      { timeout: 15_000 },
    )
    .toEqual(names);
}

async function chooseAgentProfileAction(page: Page, name: string, action: string): Promise<void> {
  const row = agentProfileRow(page, name);
  await row.locator('[data-testid^="agent-profile-menu-"]').click();
  await page.getByRole("menuitem", { name: action, exact: true }).click();
}

export async function moveAgentProfileUp(page: Page, name: string): Promise<void> {
  await chooseAgentProfileAction(page, name, "Move up");
}

export async function moveAgentProfileDown(page: Page, name: string): Promise<void> {
  await chooseAgentProfileAction(page, name, "Move down");
}

/**
 * The remove confirmation is `window.confirm` on browser web, so the dialog is
 * consumed here — and its text is asserted, since naming the profile is the
 * whole point of confirming.
 */
export async function removeAgentProfile(page: Page, name: string): Promise<void> {
  const dialogMessage = waitForConfirm(page).then(async (dialog) => {
    const message = dialog.message();
    await dialog.accept();
    return message;
  });
  await chooseAgentProfileAction(page, name, "Remove");
  expect(await dialogMessage).toContain(`Remove "${name}"?`);
  await expect(agentProfileRow(page, name)).toHaveCount(0, { timeout: 30_000 });
}

// ─── Settings: the edit modal ──────────────────────────────────────────────

export interface AgentProfileDraft {
  name?: string;
  provider?: string;
  model?: string;
  thinking?: string;
  mode?: string;
  notes?: string;
}

function editModal(page: Page): Locator {
  return page.locator(
    '[data-testid="agent-profile-drawer"], [data-testid="agent-profile-edit-modal"]',
  );
}

async function ensureAdvancedFieldsExpanded(page: Page): Promise<void> {
  const toggle = editModal(page).getByTestId("agent-profile-customize");
  if ((await toggle.count()) > 0 && (await toggle.getAttribute("aria-expanded")) === "false") {
    await toggle.click();
  }
}

async function chooseSelectFieldOption(
  page: Page,
  input: { field: "mode" | "thinking"; option: string },
): Promise<void> {
  await ensureAdvancedFieldsExpanded(page);
  if (input.field === "thinking") {
    await editModal(page).getByRole("tab", { name: input.option, exact: true }).click();
    await expect(
      editModal(page).getByRole("tab", { name: input.option, exact: true }),
    ).toHaveAttribute("aria-selected", "true");
    return;
  }
  await editModal(page).getByTestId(`agent-profile-${input.field}-trigger`).click();
  const option = page
    .getByTestId("combobox-desktop-container")
    .getByRole("option", { name: input.option, exact: true });
  await expect(option).toBeVisible({ timeout: 30_000 });
  await option.click();
  await expect(editModal(page).getByTestId(`agent-profile-${input.field}-trigger`)).toContainText(
    input.option,
  );
}

async function chooseAgentProfileModel(
  page: Page,
  provider: string,
  model?: string,
): Promise<void> {
  const modal = editModal(page);
  await modal.getByTestId("agent-profile-model-trigger").click();
  const picker = page.getByTestId("combobox-desktop-container");
  const providers = picker.locator('[data-testid^="model-provider-"]');
  if ((await providers.count()) > 0) {
    await providers.filter({ has: page.getByText(provider, { exact: true }) }).click();
  }
  await expectModelProviderSelected(page, provider);
  if (model !== undefined) {
    await picker.locator('[data-testid^="model-row-"]').filter({ hasText: model }).click();
  }
  if (model !== undefined) {
    await expect(modal.getByTestId("agent-profile-model-trigger")).toContainText(model);
  }
}

async function fillAgentProfileForm(page: Page, draft: AgentProfileDraft): Promise<void> {
  const modal = editModal(page);
  if (draft.name !== undefined) {
    await modal.getByRole("textbox", { name: "Name", exact: true }).fill(draft.name);
  }
  // Provider and model share the new combined model picker.
  if (draft.provider !== undefined) {
    await chooseAgentProfileModel(page, draft.provider, draft.model);
  } else if (draft.model !== undefined) {
    await modal.getByTestId("agent-profile-model-trigger").click();
    await page
      .getByTestId("combobox-desktop-container")
      .locator('[data-testid^="model-row-"]')
      .filter({ hasText: draft.model })
      .click();
  }
  // Thinking after model: switching the model can change its available levels.
  if (draft.thinking !== undefined) {
    await chooseSelectFieldOption(page, { field: "thinking", option: draft.thinking });
  }
  if (draft.mode !== undefined) {
    await chooseSelectFieldOption(page, { field: "mode", option: draft.mode });
  }
  if (draft.notes !== undefined) {
    await modal.getByRole("textbox", { name: "When to use", exact: true }).fill(draft.notes);
  }
}

async function saveAgentProfile(page: Page): Promise<void> {
  await editModal(page).getByTestId("agent-profile-save-button").click();
  await expect(editModal(page)).toHaveCount(0, { timeout: 30_000 });
}

export async function createAgentProfile(page: Page, draft: AgentProfileDraft): Promise<void> {
  await page.getByTestId("agent-profiles-add-button").click();
  await expect(editModal(page)).toBeVisible({ timeout: 30_000 });
  await fillAgentProfileForm(page, draft);
  await saveAgentProfile(page);
}

export async function createAgentProfileFromEmptyState(
  page: Page,
  draft: AgentProfileDraft,
): Promise<void> {
  await page
    .getByTestId("agent-profiles-card")
    .getByRole("button", { name: "New profile", exact: true })
    .click();
  await expect(editModal(page)).toBeVisible({ timeout: 30_000 });
  await fillAgentProfileForm(page, draft);
  await saveAgentProfile(page);
}

export async function editAgentProfile(
  page: Page,
  name: string,
  changes: AgentProfileDraft,
): Promise<void> {
  await agentProfileRow(page, name).click();
  await expect(editModal(page)).toBeVisible({ timeout: 30_000 });
  await fillAgentProfileForm(page, changes);
  await saveAgentProfile(page);
}

/** Opens the modal for a profile purely to read back what it stored. */
export async function expectAgentProfileForm(
  page: Page,
  name: string,
  expected: { provider?: string; model?: string; mode?: string; notes?: string },
): Promise<void> {
  await agentProfileRow(page, name).click();
  const modal = editModal(page);
  await expect(modal).toBeVisible({ timeout: 30_000 });
  await expect(modal.getByRole("textbox", { name: "Name", exact: true })).toHaveValue(name);
  const notesHint = modal.getByTestId("agent-profile-notes-field-hint");
  await expect(notesHint).toHaveText(
    "Helps agents choose this profile when starting another agent.",
  );
  expect(await notesHint.evaluate((element) => getComputedStyle(element).webkitLineClamp)).not.toBe(
    "1",
  );
  if (expected.provider !== undefined) {
    await modal.getByTestId("agent-profile-model-trigger").click();
    await expectModelProviderSelected(page, expected.provider);
    await page.keyboard.press("Escape");
    await expect(pickerViewport(page)).toHaveCount(0);
    await expect(modal).toBeVisible();
  }
  if (expected.model !== undefined) {
    await expect(modal.getByTestId("agent-profile-model-trigger")).toContainText(expected.model);
  }
  if (expected.mode !== undefined) {
    await ensureAdvancedFieldsExpanded(page);
    await expect(modal.getByTestId("agent-profile-mode-trigger")).toContainText(expected.mode);
  }
  if (expected.notes !== undefined) {
    await expect(modal.getByRole("textbox", { name: "When to use", exact: true })).toHaveValue(
      expected.notes,
    );
  }
  await modal.getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(editModal(page)).toHaveCount(0, { timeout: 30_000 });
}

// ─── The model picker ──────────────────────────────────────────────────────

/** Desktop web renders the model browser inside the combobox popover. */
function pickerViewport(page: Page): Locator {
  return page.getByTestId("combobox-desktop-container");
}

async function expectModelProviderSelected(page: Page, provider: string): Promise<void> {
  await expect(
    pickerViewport(page).getByRole("button", {
      name: `Open ${provider} settings`,
      exact: true,
    }),
  ).toBeVisible();
}

// The popover zooms in as it opens; measure it once the animation is over.
async function settledBox(locator: Locator) {
  await locator.evaluate((element) =>
    Promise.all(
      element.getAnimations().map((animation) => animation.finished.catch(() => undefined)),
    ),
  );
  return locator.boundingBox();
}

export async function openModelPicker(page: Page): Promise<void> {
  await page.getByTestId("combined-model-selector").filter({ visible: true }).first().click();
  await expect(pickerViewport(page)).toBeVisible({ timeout: 30_000 });
}

export async function closeModelPicker(page: Page): Promise<void> {
  // Escape closes the topmost layer first: a tooltip shown under the pointer, then the picker.
  await expect(async () => {
    await page.keyboard.press("Escape");
    await expect(pickerViewport(page)).toHaveCount(0, { timeout: 1_000 });
  }).toPass({ timeout: 30_000 });
}

export function profilePickerRow(page: Page, name: string): Locator {
  return pickerViewport(page)
    .locator('[data-testid^="model-profile-row-"]')
    .filter({ hasText: name });
}

/**
 * Profiles are pinned above the provider list, so "pinned" is an ordering claim:
 * the profile row's top edge sits above every provider row's.
 */
export async function expectProfilePinnedAboveProviders(
  page: Page,
  input: { name: string; summary: string },
): Promise<void> {
  const viewport = pickerViewport(page);
  await expect(viewport.getByText("Profiles", { exact: true })).toBeVisible({ timeout: 30_000 });
  const row = profilePickerRow(page, input.name);
  await expect(row).toBeVisible({ timeout: 30_000 });
  await expect(row.getByText(input.summary, { exact: true })).toBeVisible();

  const profileTop = await boxTop(row);
  const providerRows = viewport.locator('[data-testid^="model-provider-"]');
  await expect(providerRows.first()).toBeVisible();
  const providerCount = await providerRows.count();
  for (let index = 0; index < providerCount; index += 1) {
    expect(profileTop).toBeLessThan(await boxTop(providerRows.nth(index)));
  }
}

export async function expectProfileVisibleForProvider(
  page: Page,
  input: { name: string; summary: string },
): Promise<void> {
  const viewport = pickerViewport(page);
  await expect(viewport.getByText("Profiles", { exact: true })).toBeVisible({ timeout: 30_000 });
  const row = profilePickerRow(page, input.name);
  await expect(row).toBeVisible({ timeout: 30_000 });
  await expect(row.getByText(input.summary, { exact: true })).toBeVisible();
}

export async function expectProfileEditIsPencilOnly(page: Page): Promise<void> {
  const viewport = pickerViewport(page);
  await expect(
    viewport.getByRole("button", { name: "Edit agent profiles", exact: true }),
  ).toBeVisible();
  await expect(viewport.getByText("Edit", { exact: true })).toHaveCount(0);
}

export async function expectAgentProfilesEmptyPrompt(page: Page): Promise<void> {
  const viewport = pickerViewport(page);
  await expect(viewport.getByText("Profiles", { exact: true })).toHaveCount(0);
  await expect(
    viewport.getByRole("button", { name: "Edit agent profiles", exact: true }),
  ).toHaveCount(0);
  await expect(viewport.getByRole("button", { name: "Create profile", exact: true })).toBeVisible({
    timeout: 30_000,
  });
}

export async function expectProfileEditTooltip(page: Page): Promise<void> {
  const edit = pickerViewport(page).getByRole("button", {
    name: "Edit agent profiles",
    exact: true,
  });
  await edit.hover();
  await expect(page.getByText("Edit agent profiles", { exact: true })).toBeVisible();
}

export async function openAgentProfilesFromEmptyPrompt(page: Page): Promise<void> {
  await pickerViewport(page).getByRole("button", { name: "Create profile", exact: true }).click();
  await expect(page.getByTestId("agent-profiles-card")).toBeVisible({ timeout: 30_000 });
}

async function boxTop(locator: Locator): Promise<number> {
  const box = await locator.boundingBox();
  if (!box) {
    throw new Error("Expected a laid-out element to measure");
  }
  return box.y;
}

export async function applyProfileFromPicker(page: Page, name: string): Promise<void> {
  const profilesRail = pickerViewport(page).getByTestId("model-picker-rail-profiles");
  if ((await profilesRail.count()) > 0) {
    await profilesRail.click();
  }
  await profilePickerRow(page, name).click();
  await expect(pickerViewport(page)).toHaveCount(0, { timeout: 30_000 });
}

/**
 * Applying a profile materializes it and forgets it: nothing in the root view
 * claims selection. Model rows do carry `aria-selected`, so a count of zero here
 * is the absence of a checkmark, not the absence of the attribute everywhere.
 */
export async function expectNothingSelectedInPickerRoot(page: Page): Promise<void> {
  await expect(pickerViewport(page).locator("[aria-selected]")).toHaveCount(0);
}

export async function expectAgentProfilesEditShortcut(page: Page): Promise<void> {
  await expect(
    pickerViewport(page).getByRole("button", { name: "Edit agent profiles", exact: true }),
  ).toBeVisible({ timeout: 30_000 });
}

export async function drillIntoProvider(page: Page, providerId: string): Promise<void> {
  await pickerViewport(page).getByTestId(`model-provider-${providerId}`).click();
}

export async function expectModelRowSelected(
  page: Page,
  input: { provider: string; modelId: string },
): Promise<void> {
  await expect(
    pickerViewport(page).getByTestId(`model-row-${input.provider}-${input.modelId}`),
  ).toHaveAttribute("aria-selected", "true", { timeout: 30_000 });
}

// ─── Cross-provider model search ───────────────────────────────────────────

export async function searchAllModels(page: Page, query: string): Promise<void> {
  const input = pickerViewport(page).getByTestId("model-search-input");
  await expect(input).toBeVisible({ timeout: 30_000 });
  await input.fill(query);
}

export async function expectModelSearchResult(
  page: Page,
  expected: { provider: string; modelId: string; providerLabel: string; modelLabel: string },
): Promise<void> {
  const row = pickerViewport(page).getByTestId(
    `model-row-${expected.provider}-${expected.modelId}`,
  );
  await expect(row).toBeVisible({ timeout: 30_000 });
  await expect(row.getByText(expected.modelLabel, { exact: true })).toBeVisible();
  await expect(
    row.getByText(new RegExp(`^${escapeForRegex(expected.providerLabel)}\\b`)),
  ).toBeVisible();
}

function escapeForRegex(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

/** Search results replace the whole root view, pinned profiles included. */
export async function expectPinnedProfilesHidden(page: Page): Promise<void> {
  await expect(pickerViewport(page).locator('[data-testid^="model-profile-row-"]')).toHaveCount(0);
}

export async function expectModelSearchEmptyState(page: Page, query: string): Promise<void> {
  const empty = page.getByTestId("model-search-empty");
  await expect(empty).toBeVisible({ timeout: 30_000 });
  await expect(empty.getByText(`No models match "${query}"`, { exact: true })).toBeVisible();
}

export async function readModelPickerHeight(page: Page): Promise<number> {
  const box = await settledBox(pickerViewport(page));
  if (!box) {
    throw new Error("Expected the model picker to be laid out");
  }
  return box.height;
}

export async function readModelPickerWidth(page: Page): Promise<number> {
  const box = await settledBox(pickerViewport(page));
  if (!box) {
    throw new Error("Expected the model picker to be laid out");
  }
  return box.width;
}

export async function expectModelPickerHeight(page: Page, expectedHeight: number): Promise<void> {
  // The first results paint at the loading frame's taller size on a loaded runner; give the
  // virtualized list time to settle instead of spending a Playwright retry on it.
  await expect.poll(() => readModelPickerHeight(page), { timeout: 20_000 }).toBe(expectedHeight);
}

export async function expectModelPickerWidth(page: Page, expectedWidth: number): Promise<void> {
  await expect.poll(() => readModelPickerWidth(page), { timeout: 20_000 }).toBe(expectedWidth);
}

export async function expectSearchResultsVirtualized(
  page: Page,
  input: { provider: string; total: number },
): Promise<void> {
  const mountedRows = pickerViewport(page).locator(`[data-testid^="model-row-${input.provider}-"]`);
  await expect.poll(() => mountedRows.count()).toBeGreaterThan(0);
  expect(await mountedRows.count()).toBeLessThan(input.total);
}

// ─── Composer agent controls ───────────────────────────────────────────────

export async function expectComposerModel(page: Page, modelLabel: string): Promise<void> {
  await expect(
    page.getByRole("button", { name: `Select model (${modelLabel})`, exact: true }),
  ).toBeVisible({ timeout: 30_000 });
}

export async function expectComposerMode(page: Page, modeLabel: string): Promise<void> {
  await expect(
    page.getByRole("button", { name: `Select agent mode (${modeLabel})`, exact: true }).first(),
  ).toBeVisible({ timeout: 30_000 });
}

/** The composer never shows the profile's name — a profile is not a selection. */
export async function expectComposerDoesNotName(page: Page, profileName: string): Promise<void> {
  await expect(
    page.locator('[data-testid="message-input-root"]:visible').getByText(profileName),
  ).toHaveCount(0);
}
