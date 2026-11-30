import { expect, type Locator, type Page } from "@playwright/test";
import { openSettings } from "./app";
import { topLevelNavItem } from "./sidebar-chrome";
import { clickSettingsBackToWorkspace, openSettingsSection } from "./settings";

const APP_SETTINGS_KEY = "@byspace:app-settings";

/**
 * Persisted nav key -> the testID the app shell renders that item with. Mirrors the app's
 * `SIDEBAR_NAV_TEST_IDS`; the shell renders them on the Workspaces header or inside the top
 * sidebar region, and both keep the same ids so this table does not care which is showing.
 */
const SHELL_ROW_TEST_IDS = {
  "new-workspace": "sidebar-global-new-workspace",
  history: "sidebar-sessions",
  "add-project": "sidebar-add-project",
  search: "sidebar-search",
  schedules: "sidebar-schedules",
  tunnels: "sidebar-tunnels",
  hosts: "sidebar-hosts-trigger",
  "import-session": "sidebar-import-session",
  help: "sidebar-help",
  settings: "sidebar-settings",
} as const;

export type SidebarNavKey = keyof typeof SHELL_ROW_TEST_IDS;

import type { SidebarNavPreference } from "@/sidebar-nav/model";
export type { SidebarNavPreference };

function shellRow(page: Page, key: SidebarNavKey): Locator {
  return topLevelNavItem(page, SHELL_ROW_TEST_IDS[key]);
}

function settingsRow(page: Page, key: SidebarNavKey): Locator {
  return page.getByTestId(`sidebar-nav-item-${key}`);
}

function itemLabel(key: SidebarNavKey): string {
  return {
    "new-workspace": "New workspace",
    history: "History",
    "add-project": "Add project",
    search: "Search",
    schedules: "Schedules",
    tunnels: "Tunnels",
    hosts: "Hosts",
    "import-session": "Import session",
    help: "Help",
    settings: "Settings",
  }[key];
}

async function rowTop(locator: Locator): Promise<number | null> {
  const box = await locator.boundingBox();
  return box?.y ?? null;
}

export async function seedSidebarNavPreferences(
  page: Page,
  preferences: SidebarNavPreference[],
): Promise<void> {
  await page.addInitScript(
    ({ key, sidebarNavItems }) => {
      localStorage.setItem(key, JSON.stringify({ sidebarNavItems }));
    },
    { key: APP_SETTINGS_KEY, sidebarNavItems: preferences },
  );
}

export async function openSidebarNavSettings(page: Page): Promise<void> {
  await openSettings(page);
  await openSettingsSection(page, "appearance");
  await expect(page.getByTestId("sidebar-nav-section")).toBeVisible({ timeout: 30_000 });
}

export async function leaveSettings(page: Page): Promise<void> {
  await clickSettingsBackToWorkspace(page);
}

export async function moveSidebarNavItemUp(page: Page, key: SidebarNavKey): Promise<void> {
  await settingsRow(page, key).getByRole("button", { name: "Move up", exact: true }).click();
}

export async function toggleSidebarNavItemCompact(page: Page, key: SidebarNavKey): Promise<void> {
  await page.getByTestId(`sidebar-nav-compact-${key}`).click();
}

export async function setSidebarNavItemVisible(
  page: Page,
  key: SidebarNavKey,
  visible: boolean,
): Promise<void> {
  const toggle = settingsRow(page, key).getByRole("switch", {
    name: itemLabel(key),
    exact: true,
  });
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-checked", String(visible));
}

export async function expectSidebarNavSettingsRow(
  page: Page,
  expected: { key: SidebarNavKey; label: string; visible: boolean },
): Promise<void> {
  const row = settingsRow(page, expected.key);
  await expect(row).toBeVisible();
  await expect(row.getByText(expected.label, { exact: true })).toBeVisible();
  const toggle = row.getByRole("switch", { name: expected.label, exact: true });
  await expect(toggle).toHaveAccessibleName(expected.label);
  await expect(toggle).toHaveAttribute("aria-checked", String(expected.visible));
}

export async function expectSidebarNavSettingsOrder(
  page: Page,
  keys: SidebarNavKey[],
): Promise<void> {
  await expectVerticalOrder(keys, (key) => settingsRow(page, key), "sidebar nav settings rows");
}

/**
 * The order of the items shown directly in the top sidebar icon grid (top-to-bottom, then
 * left-to-right).
 *
 * New workspace and History are deliberately not accepted here: they live on the Workspaces
 * header, which sits *below* the top region. Use `expectHeaderNavOrder` for those.
 */
export async function expectSidebarOrder(page: Page, keys: SidebarNavKey[]): Promise<void> {
  await expect
    .poll(
      async () => {
        const measured = await Promise.all(
          keys.map(async (key) => {
            const box = await shellRow(page, key).boundingBox();
            return { key, top: box?.y ?? null, left: box?.x ?? null };
          }),
        );
        if (
          !measured.every(
            (entry): entry is { key: SidebarNavKey; top: number; left: number } =>
              entry.top !== null && entry.left !== null,
          )
        ) {
          return null;
        }
        return measured
          .sort((a, b) => (Math.abs(a.top - b.top) > 4 ? a.top - b.top : a.left - b.left))
          .map((entry) => entry.key);
      },
      { message: "Expected app shell sidebar items in order", timeout: 15_000 },
    )
    .toEqual(keys);
}

/**
 * The Workspaces header's icon buttons: always on screen, in a fixed left-to-right order.
 *
 * Horizontal, unlike every other order assertion here — these are one row of controls, so reading
 * them top-to-bottom would compare a number they all share.
 */
export async function expectHeaderNavOrder(
  page: Page,
  keys: readonly SidebarNavKey[],
): Promise<void> {
  await expect
    .poll(
      async () => {
        const measured = await Promise.all(
          keys.map(async (key) => {
            const box = await shellRow(page, key).boundingBox();
            return { key, left: box?.x ?? null };
          }),
        );
        if (
          !measured.every(
            (entry): entry is { key: SidebarNavKey; left: number } => entry.left !== null,
          )
        ) {
          return null;
        }
        return measured.sort((a, b) => a.left - b.left).map((entry) => entry.key);
      },
      { message: "Expected the Workspaces header buttons in order", timeout: 15_000 },
    )
    .toEqual(keys);
}

export async function expectSidebarItemHidden(page: Page, key: SidebarNavKey): Promise<void> {
  await expect(topLevelNavItem(page, SHELL_ROW_TEST_IDS[key])).toHaveCount(0);
}

/** The two the Workspaces header owns, in the order the header draws them. */
export const HEADER_NAV_KEYS: readonly SidebarNavKey[] = ["new-workspace", "history"];

/** The eight items in the top sidebar region, in default order. */
export const DEFAULT_TOP_NAV_KEYS: SidebarNavKey[] = [
  "add-project",
  "search",
  "schedules",
  "tunnels",
  "hosts",
  "import-session",
  "help",
  "settings",
];

/** The four items shown directly in the top icon bar by default. */
export const DEFAULT_ICON_BAR_KEYS: SidebarNavKey[] = [
  "add-project",
  "search",
  "hosts",
  "settings",
];

export async function expectStoredSidebarNav(
  page: Page,
  expected: SidebarNavPreference[],
): Promise<void> {
  await expect
    .poll(
      () =>
        page.evaluate((key) => {
          const raw = localStorage.getItem(key);
          return raw ? (JSON.parse(raw).sidebarNavItems ?? null) : null;
        }, APP_SETTINGS_KEY),
      { timeout: 15_000 },
    )
    .toEqual(expected);
}

async function expectVerticalOrder(
  keys: SidebarNavKey[],
  locate: (key: SidebarNavKey) => Locator,
  subject: string,
): Promise<void> {
  await expect
    .poll(
      async () => {
        const measured = await Promise.all(
          keys.map(async (key) => ({ key, top: await rowTop(locate(key)) })),
        );
        if (
          !measured.every(
            (entry): entry is { key: SidebarNavKey; top: number } => entry.top !== null,
          )
        )
          return null;
        return measured.sort((a, b) => a.top - b.top).map((entry) => entry.key);
      },
      { message: `Expected ${subject} in order`, timeout: 15_000 },
    )
    .toEqual(keys);
}
