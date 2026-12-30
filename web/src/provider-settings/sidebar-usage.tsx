import { useState, useCallback } from "react";
import { useTranslation } from "react-i18next";
import { Gauge, RefreshCw } from "lucide-react";
import { useHosts } from "@/runtime/host-runtime";
import { useActiveWorkspaceSelection } from "@/stores/navigation-active-workspace-store";
import { useIsCompactFormFactor } from "@/constants/layout";
import { Dialog, DialogTitle, DialogContent, DialogTrigger } from "@/ui/dialog";
import { SheetContent } from "@/ui/sheet";
import { Button } from "@/ui/button";
import { Select, SelectTrigger, SelectValue, SelectContent, SelectItem } from "@/ui/select";
import { Spinner } from "@/ui/spinner";
import { useUsageView, type UsageView } from "./usage-view";
import { UsageBar, UsageCards } from "./usage-cards";

function PinnedMeters({ state }: { state: UsageView }) {
  const { t } = useTranslation();
  const pins = state.cards.flatMap(({ report, rows }) =>
    rows
      .filter((row) => row.pinnable && state.selected.includes(row.key))
      .map((row) => ({ report, row })),
  );
  if (!pins.length) return <span>{t("usage.title")}</span>;
  return (
    <span className="flex min-w-0 flex-1 items-center gap-2 text-xs tabular-nums">
      {pins.slice(0, 2).map(({ report, row }) => {
        const label = [
          report.displayName,
          report.accountLabel,
          row.label,
          row.value,
          row.hint ? t("usage.reset", { time: row.hint }) : null,
          report.error,
        ]
          .filter(Boolean)
          .join(" · ");
        return (
          <span
            key={row.key}
            title={label}
            aria-label={label}
            className="flex min-w-0 flex-1 flex-col gap-0.5"
          >
            <span className="truncate text-left text-muted-foreground">
              {report.status === "available" ? "" : "⚠ "}
              {report.displayName}
            </span>
            <span className="flex items-center gap-1">
              <span className="truncate">{row.short}</span>
              <span className="ml-auto max-w-full shrink-0 truncate">{row.value}</span>
            </span>
            {row.percent !== null ? <UsageBar percent={row.percent} /> : null}
          </span>
        );
      })}
      {pins.length > 2 ? <span>+{pins.length - 2}</span> : null}
    </span>
  );
}

export function SidebarUsage() {
  const hosts = useHosts();
  const active = useActiveWorkspaceSelection()?.serverId;
  const initial = hosts.find((host) => host.serverId === active) ?? hosts[0];
  if (!initial) return null;
  return <UsageDialog key={initial.serverId} initial={initial.serverId} />;
}

function UsageDialog({ initial }: { initial: string }) {
  const hosts = useHosts();
  const [selected, setSelected] = useState(initial);
  const serverId = hosts.some((host) => host.serverId === selected) ? selected : initial;
  const state = useUsageView(serverId);
  const { t } = useTranslation();
  const compact = useIsCompactFormFactor();
  const { refresh } = state;
  const { mutate, isPending } = refresh;
  const { refetch } = state.query;
  const refreshAll = useCallback(() => mutate(null), [mutate]);
  const onOpenChange = useCallback(
    (open: boolean) => {
      if (open && state.connected && !isPending) void refetch();
    },
    [state.connected, isPending, refetch],
  );
  const body = (
    <>
      <div className="flex items-center gap-3 pr-8">
        <DialogTitle>{t("usage.title")}</DialogTitle>
        <Button
          variant="ghost"
          size="sm"
          className="ml-auto"
          disabled={state.loading || refresh.isPending || !state.cards.some((c) => c.canRefresh)}
          onClick={refreshAll}
        >
          {refresh.isPending ? <Spinner /> : <RefreshCw />}
          {t("usage.all")}
        </Button>
      </div>
      <Select value={serverId} onValueChange={setSelected}>
        <SelectTrigger
          aria-label={t("settings.providers.detail.accountHost")}
          className="w-full min-w-0"
        >
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {hosts.map((host) => (
            <SelectItem value={host.serverId} key={host.serverId}>
              {host.label} · {host.serverId}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      <div
        key={serverId}
        className="flex min-h-0 flex-col gap-2 overflow-y-auto overscroll-contain"
      >
        <UsageCards state={state} />
      </div>
    </>
  );
  return (
    <Dialog onOpenChange={onOpenChange}>
      <DialogTrigger asChild>
        <Button
          variant="ghost"
          aria-label={t("usage.title")}
          data-testid="sidebar-usage"
          className="mx-2 h-auto min-h-10 min-w-0 justify-start gap-2 px-2 text-sidebar-foreground hover:bg-sidebar-accent"
        >
          <Gauge />
          <PinnedMeters state={state} />
        </Button>
      </DialogTrigger>
      {compact ? (
        <SheetContent
          side="bottom"
          aria-describedby={undefined}
          className="h-[85dvh] max-h-[85dvh] gap-3 rounded-t-xl p-4 pb-[max(1rem,env(safe-area-inset-bottom))]"
        >
          {body}
        </SheetContent>
      ) : (
        <DialogContent
          aria-describedby={undefined}
          className="flex h-[min(80dvh,720px)] flex-col gap-3 sm:max-w-lg"
        >
          {body}
        </DialogContent>
      )}
    </Dialog>
  );
}
