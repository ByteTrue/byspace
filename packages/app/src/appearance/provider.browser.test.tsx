import appPackage from "../../package.json";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, useLayoutEffect, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { UnistylesRuntime } from "react-native-unistyles";
import { afterEach, describe, expect, it, vi } from "vitest";
import AsyncStorage from "@react-native-async-storage/async-storage";
import { APP_SETTINGS_KEY, DEFAULT_CLIENT_SETTINGS, useAppSettings } from "@/hooks/use-settings";
import { APP_SETTINGS_QUERY_KEY } from "@/hooks/use-settings/storage";
import { getHostRuntimeStore } from "@/runtime/host-runtime";
import { useSessionStore } from "@/stores/session-store";
import { darkPureBlackTheme, darkTheme, THEME_TO_UNISTYLES } from "@/styles/theme";
import { AppearanceProvider, useContributedThemes } from "./provider";
import { useThemeOptions } from "./theme-options";

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });

async function setHostProfiles(serverIds: readonly string[]): Promise<void> {
  const store = getHostRuntimeStore();
  for (const host of store.getHosts()) {
    if (!serverIds.includes(host.serverId)) {
      await store.removeHost(host.serverId);
    }
  }
  for (const [index, serverId] of serverIds.entries()) {
    if (!store.getHosts().some((host) => host.serverId === serverId)) {
      await store.upsertConnectionFromListen({
        serverId,
        hostname: serverId,
        listenAddress: `127.0.0.1:${59990 + index}`,
      });
    }
  }
}

interface ProbeSnapshot {
  selectedServerId: string | null;
  selectedSwatch: string | null;
  selectedOptionId: string | null;
  systemSelected: boolean;
  theme: string;
}

let latestProbe: ProbeSnapshot | null = null;
const recordedSelections: Array<{ serverId: string | null; swatch: string | null }> = [];
let selectBuiltInFn: ((id: string) => void) | null = null;
let resetSettingsFn: (() => Promise<void>) | null = null;

function Probe() {
  const { settings, resetSettings } = useAppSettings();
  const { selected } = useContributedThemes();
  const options = useThemeOptions();
  const systemOption = options.find((option) => option.id === "system");

  latestProbe = {
    selectedServerId: selected?.serverId ?? null,
    selectedSwatch: selected?.swatch ?? null,
    selectedOptionId: options.find((option) => option.selected)?.id ?? null,
    systemSelected: systemOption?.selected ?? false,
    theme: settings.theme,
  };
  recordedSelections.push({
    serverId: selected?.serverId ?? null,
    swatch: selected?.swatch ?? null,
  });
  selectBuiltInFn = (id: string) => {
    const option = options.find((candidate) => candidate.id === id);
    if (!option) throw new Error(`No "${id}" theme in the picker`);
    option.select();
  };
  resetSettingsFn = resetSettings;
  return null;
}

let container: HTMLDivElement | null = null;
let root: Root | null = null;

async function flushEffects(): Promise<void> {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 20));
  });
}

async function mountProvider(wrapper?: (children: ReactNode) => ReactNode): Promise<QueryClient> {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  const tree = (
    <QueryClientProvider client={queryClient}>
      <AppearanceProvider>
        <Probe />
      </AppearanceProvider>
    </QueryClientProvider>
  );
  await act(async () => {
    root!.render(wrapper ? wrapper(tree) : tree);
  });
  await flushEffects();
  return queryClient;
}

async function readStoredAppSettings(): Promise<Record<string, unknown> | null> {
  const raw = await AsyncStorage.getItem(APP_SETTINGS_KEY);
  return raw ? (JSON.parse(raw) as Record<string, unknown>) : null;
}

afterEach(async () => {
  if (root) {
    await act(async () => {
      root?.unmount();
    });
    root = null;
  }
  container?.remove();
  container = null;
  latestProbe = null;
  recordedSelections.length = 0;
  selectBuiltInFn = null;
  resetSettingsFn = null;
  for (const host of getHostRuntimeStore().getHosts()) {
    await getHostRuntimeStore().removeHost(host.serverId);
  }
  useSessionStore.setState({ sessions: {} });
  await AsyncStorage.clear();
});

describe("AppearanceProvider System dark side", () => {
  const PURE_BLACK = darkPureBlackTheme.colors.surface0;
  const TEAL = darkTheme.colors.surface0;
  const surface = (name: "light" | "dark" | (typeof THEME_TO_UNISTYLES)["dark"]) =>
    UnistylesRuntime.getTheme(name).colors.surface0;

  /** Picks a tile and waits until that tile is selected and `saved` is what storage holds. */
  async function select(id: string, saved: string): Promise<void> {
    if (!selectBuiltInFn) throw new Error("The theme picker is not mounted");
    const pick = selectBuiltInFn;
    await act(async () => pick(id));
    await vi.waitFor(async () => {
      expect(latestProbe).toMatchObject({ theme: saved, selectedOptionId: id });
      expect((await readStoredAppSettings())?.theme).toBe(saved);
    });
  }

  it("is pure black on a new install", async () => {
    await mountProvider();

    expect(latestProbe).toMatchObject({ theme: "system", systemSelected: true });
    expect(UnistylesRuntime.hasAdaptiveThemes).toBe(true);
    expect(surface("dark")).toBe(PURE_BLACK);
    expect(surface("light")).toBe("#ffffff");
  });

  it("stays teal for an existing install until it leaves System", async () => {
    await AsyncStorage.setItem(APP_SETTINGS_KEY, JSON.stringify({ theme: "auto" }));
    await mountProvider();

    expect(latestProbe).toMatchObject({ theme: "auto", systemSelected: true });
    expect(UnistylesRuntime.hasAdaptiveThemes).toBe(true);
    expect(surface("dark")).toBe(TEAL);

    await select("system", "auto");
    expect(surface("dark")).toBe(TEAL);

    await select("light", "light");
    expect(UnistylesRuntime.hasAdaptiveThemes).toBe(false);

    await select("system", "system");
    expect(UnistylesRuntime.hasAdaptiveThemes).toBe(true);
    expect(surface("dark")).toBe(PURE_BLACK);
  });

  it("leaves the Dark theme teal", async () => {
    await mountProvider();
    await select("dark", "dark");

    expect(UnistylesRuntime.hasAdaptiveThemes).toBe(false);
    expect(UnistylesRuntime.themeName).toBe(THEME_TO_UNISTYLES.dark);
    expect(surface(THEME_TO_UNISTYLES.dark)).toBe(TEAL);
  });

  it("renders children on the first commit when settings are synchronously hydrated", async () => {
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    queryClient.setQueryData(APP_SETTINGS_QUERY_KEY, {
      ...DEFAULT_CLIENT_SETTINGS,
      theme: "claude",
    });

    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);

    let childPresentOnFirstCommit = false;
    function FirstCommitObserver() {
      useLayoutEffect(() => {
        childPresentOnFirstCommit = container?.querySelector("[data-hydrated-child]") !== null;
      }, []);
      return null;
    }

    await act(async () => {
      root!.render(
        <QueryClientProvider client={queryClient}>
          <AppearanceProvider>
            <div data-hydrated-child="true">
              <Probe />
            </div>
          </AppearanceProvider>
          <FirstCommitObserver />
        </QueryClientProvider>,
      );
    });

    expect(childPresentOnFirstCommit).toBe(true);
    expect(UnistylesRuntime.themeName).toBe(THEME_TO_UNISTYLES.claude);

    await select("light", "light");
    expect(UnistylesRuntime.themeName).toBe("light");
  });
});
