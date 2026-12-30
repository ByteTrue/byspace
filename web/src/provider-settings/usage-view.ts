import { useAppSettings } from "@/hooks/use-settings";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { z } from "zod";
import { useFetchQueries, useFetchQuery } from "@/data/query";
import localStorageAsync from "@/platform/local-storage-async";
import { readValidatedJson } from "@/storage/validated-storage";
import { useHostRuntimeConnection, useHostRuntimeConnectionEpoch } from "@/runtime/host-runtime";
import type { ProviderAccountUsageSchema } from "@/protocol/messages";
import { useAccountReports, visibilityOptions } from "./account-usage";
import { accountUsagePresentation } from "./account-usage-presentation";
import { refreshAccountUsage } from "./account-usage-refresh";

const preferences = z.object({ order: z.array(z.string()), pins: z.array(z.string()).nullable() });
type Preferences = z.infer<typeof preferences>;
type Report = z.infer<typeof ProviderAccountUsageSchema>;

function usePreferences(serverId: string) {
  const queryClient = useQueryClient();
  const key = ["usage-display", serverId];
  const storageKey = `@byspace:usage-display:${serverId}`;
  const query = useFetchQuery({
    queryKey: key,
    queryFn: async () =>
      (await readValidatedJson(localStorageAsync, storageKey, preferences)) ?? {
        order: [],
        pins: null,
      },
    dataShape: "value",
    staleTimeMs: 60000,
  });
  const save = useMutation({
    mutationKey: key,
    mutationFn: async (value: Preferences) => {
      await localStorageAsync.setItem(storageKey, JSON.stringify(value));
      return value;
    },
    onSuccess: (value) => queryClient.setQueryData(key, value),
  });
  return { query, save };
}

function share(report: Report, index: number) {
  const data = report.status === "available" ? report : report.lastSuccessful;
  const window = data?.windows[index];
  if (window)
    return window.usedPct ?? (window.remainingPct == null ? null : 100 - window.remainingPct);
  const balance = data?.balances?.[index - data.windows.length];
  if (!balance?.limit || balance.limit <= 0) return null;
  const used =
    balance.used ?? (balance.remaining == null ? null : balance.limit - balance.remaining);
  return used === null ? null : (100 * used) / balance.limit;
}

export function useUsageView(serverId: string, agentId?: string) {
  const { t, i18n } = useTranslation();
  const { query, connected, reports } = useAccountReports(serverId);
  const prefs = usePreferences(serverId);
  const { settings } = useAppSettings();
  const { order, pins } = prefs.query.data ?? { order: [], pins: null };
  const scoped = reports.filter((r) => agentId === undefined || r.agentId === agentId);
  const visibility = useFetchQueries<string[]>(
    scoped.map((report) => visibilityOptions(serverId, report.id)),
  );
  const ranks = new Map(order.map((id, index) => [id, index]));
  const sources = scoped.map((report, index) => ({
    report,
    canShow: report.status !== "missing" && report.status !== "unsupported",
    ready: visibility[index].isSuccess,
    visible: visibility[index].isSuccess && !visibility[index].data?.includes(report.id),
  }));
  const visible = sources.filter((source) => source.visible).map((source) => source.report);
  visible.sort(
    (a, b) =>
      (ranks.get(a.id) ?? Infinity) - (ranks.get(b.id) ?? Infinity) ||
      a.displayName.localeCompare(b.displayName) ||
      (a.accountLabel ?? "").localeCompare(b.accountLabel ?? "") ||
      a.id.localeCompare(b.id),
  );
  const cards = visible.map((report) => {
    const view = accountUsagePresentation(report, t, i18n.language);
    const data = report.status === "available" ? report : report.lastSuccessful;
    const rows = view.rows.map((row, index) => {
      const used = share(report, index);
      const window = data?.windows[index];
      const percent =
        window && settings.usagePercentages === "remaining"
          ? (window.remainingPct ?? (used === null ? null : 100 - used))
          : used;
      const value = window && percent !== null ? `${Math.round(percent)}%` : row.value;
      return {
        ...row,
        key: JSON.stringify([report.id, row.id]),
        value,
        percent,
        short: window?.shortLabel ?? row.label,
        pinnable: window ? percent !== null : row.id.startsWith("balance:") && value !== "—",
      };
    });
    return {
      report,
      view,
      rows,
      canRefresh:
        report.refresh !== "unsupported" &&
        report.status !== "missing" &&
        report.status !== "unsupported",
    };
  });
  const selected =
    pins ??
    cards.flatMap((card) =>
      card.rows
        .filter((row) => row.pinnable && row.id.startsWith("window:"))
        .slice(0, 1)
        .map((row) => row.key),
    );
  const connection = useHostRuntimeConnection(serverId);
  const epoch = useHostRuntimeConnectionEpoch(serverId);
  const queryClient = useQueryClient();
  const refresh = useMutation({
    mutationKey: ["usage-refresh", serverId, epoch, agentId],
    mutationFn: async (target: string | null) => {
      if (!connection) throw new Error("Host disconnected");
      const refreshSources = new Set(
        cards
          .filter((c) => c.canRefresh && (target === null || target === c.report.sourceId))
          .map((c) => c.report.sourceId),
      );
      const outcomes = await Promise.allSettled(
        [...refreshSources].map((sourceId) =>
          refreshAccountUsage({ queryClient, connection, serverId, sourceId, epoch }),
        ),
      );
      const failure = outcomes.find((result) => result.status === "rejected");
      if (failure) throw failure.reason;
    },
  });
  return {
    cards,
    sources,
    query,
    connected,
    refresh,
    selected,
    loading: query.isPending || prefs.query.isPending || visibility.some((q) => q.isPending),
    settingsError: prefs.query.isError || prefs.save.isError || visibility.some((q) => q.isError),
    saving: prefs.save.isPending,
    reorder: (next: string[]) => prefs.save.mutate({ order: next, pins }),
    toggle: (key: string) =>
      prefs.save.mutate({
        order,
        pins: selected.includes(key) ? selected.filter((k) => k !== key) : [...selected, key],
      }),
  };
}
export type UsageView = ReturnType<typeof useUsageView>;
export type UsageCardModel = UsageView["cards"][number];
