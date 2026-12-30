import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Check, ChevronLeft, ChevronRight, Gauge, RefreshCw, Settings } from "lucide-react";
import { useTranslation } from "react-i18next";
import { SettingsSection } from "@/components/settings";
import { useIsCompactFormFactor } from "@/constants/layout";
import { Button } from "@/ui/button";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/ui/dropdown-menu";
import { Sheet, SheetContent, SheetHeader, SheetTitle, SheetTrigger } from "@/ui/sheet";
import { Spinner } from "@/ui/spinner";
import { useSetUsageVisibility } from "./account-usage";
import { UsageCards } from "./usage-cards";
import { useUsageView, type UsageView } from "./usage-view";

export function HostUsageSection({ serverId, hostLabel }: { serverId: string; hostLabel: string }) {
  const { t } = useTranslation();
  const state = useUsageView(serverId);
  const { refetch } = state.query;
  const refreshReports = useCallback(() => void refetch(), [refetch]);
  const trailing = useMemo(
    () =>
      state.connected && !state.query.isError ? (
        <div className="flex items-center gap-1">
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={t("usage.refreshReports")}
            title={t("usage.refreshReports")}
            disabled={state.query.isFetching || state.refresh.isPending}
            onClick={refreshReports}
          >
            {state.query.isFetching ? <Spinner /> : <RefreshCw />}
          </Button>
          {state.sources.some(({ canShow }) => canShow) ? (
            <UsageOptions serverId={serverId} state={state} />
          ) : null}
        </div>
      ) : null,
    [state, refreshReports, serverId, t],
  );
  return (
    <SettingsSection
      title={t("usage.plan", { host: hostLabel })}
      testID="host-usage-section"
      trailing={trailing}
    >
      <UsageCards state={state} host />
    </SettingsSection>
  );
}

function UsageOptions({ serverId, state }: { serverId: string; state: UsageView }) {
  const { t } = useTranslation();
  const compact = useIsCompactFormFactor();
  const [showSources, setShowSources] = useState(false);
  const sourceTriggerRef = useRef<HTMLButtonElement>(null);
  const backRef = useRef<HTMLButtonElement>(null);
  const openSources = useCallback(() => setShowSources(true), []);
  const closeSources = useCallback(() => setShowSources(false), []);
  useEffect(() => {
    const target = showSources ? backRef.current : sourceTriggerRef.current;
    target?.focus();
  }, [showSources]);
  const visibility = useSetUsageVisibility(serverId);
  const sources = state.sources
    .filter(({ canShow }) => canShow)
    .sort((a, b) => a.report.displayName.localeCompare(b.report.displayName));
  const shown = sources.filter((source) => source.visible).length;
  const summary = t("usage.sourcesCount", { shown, total: sources.length });
  const trigger = (
    <Button
      variant="ghost"
      size="icon-sm"
      aria-label={t("usage.options")}
      title={t("usage.options")}
    >
      <Settings />
    </Button>
  );
  const error = visibility.isError ? (
    <p role="alert" className="px-2 text-sm text-destructive">
      {t("settings.providers.detail.accountVisibilityFailed")}
    </p>
  ) : null;

  if (compact) {
    return (
      <Sheet onOpenChange={closeSources}>
        <SheetTrigger asChild>{trigger}</SheetTrigger>
        <SheetContent
          side="bottom"
          className="max-h-[60dvh] gap-0 rounded-t-xl pb-[env(safe-area-inset-bottom)]"
          overlayClassName="bg-black/40 supports-backdrop-filter:backdrop-blur-none"
          aria-describedby={undefined}
        >
          <div
            aria-hidden
            className="mx-auto mt-2 h-1 w-8 shrink-0 rounded-full bg-muted-foreground"
          />
          <SheetHeader className="flex-row items-center gap-2 px-3 py-1">
            {showSources ? (
              <Button
                variant="ghost"
                size="icon-sm"
                ref={backRef}
                aria-label={t("common.actions.back")}
                onClick={closeSources}
              >
                <ChevronLeft />
              </Button>
            ) : null}
            <SheetTitle>{t(showSources ? "usage.sources" : "usage.options")}</SheetTitle>
          </SheetHeader>
          <div className="overflow-y-auto p-2">
            {showSources ? (
              <>
                {sources.map((source) => (
                  <UsageSourceOption
                    key={source.report.id}
                    source={source}
                    compact
                    saving={visibility.isPending}
                    onChange={visibility.mutate}
                  />
                ))}
              </>
            ) : (
              <Button
                variant="ghost"
                ref={sourceTriggerRef}
                className="w-full justify-start"
                onClick={openSources}
              >
                {t("usage.sources")}
                <span className="ml-auto text-muted-foreground">{summary}</span>
                <ChevronRight />
              </Button>
            )}
            {error}
          </div>
        </SheetContent>
      </Sheet>
    );
  }

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>{trigger}</DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-80">
        <DropdownMenuSub>
          <DropdownMenuSubTrigger>
            {t("usage.sources")}
            <span className="ml-auto mr-2 text-muted-foreground">{summary}</span>
          </DropdownMenuSubTrigger>
          <DropdownMenuSubContent className="max-h-80 w-56 overflow-y-auto">
            {sources.map((source) => (
              <UsageSourceOption
                key={source.report.id}
                source={source}
                saving={visibility.isPending}
                onChange={visibility.mutate}
              />
            ))}
            {error}
          </DropdownMenuSubContent>
        </DropdownMenuSub>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function keepMenuOpen(event: Event) {
  event.preventDefault();
}

function UsageSourceOption({
  source,
  compact = false,
  saving,
  onChange,
}: {
  source: UsageView["sources"][number];
  compact?: boolean;
  saving: boolean;
  onChange: ReturnType<typeof useSetUsageVisibility>["mutate"];
}) {
  const { report, ready, visible } = source;
  const change = useCallback(
    (next: boolean) => onChange({ id: report.id, visible: next }),
    [onChange, report.id],
  );
  const { displayName: label, accountLabel: hint } = report;
  const toggle = useCallback(() => change(!visible), [change, visible]);
  if (compact) {
    return (
      <Button
        variant="ghost"
        role="checkbox"
        aria-label={label}
        aria-checked={visible}
        disabled={!ready || saving}
        onClick={toggle}
        className="min-h-11 w-full justify-start py-1 text-left"
      >
        <Gauge aria-hidden className="text-muted-foreground" />
        <span className="min-w-0 flex-1">
          <span className="block truncate">{label}</span>
          {hint ? (
            <span className="block truncate text-xs text-muted-foreground">{hint}</span>
          ) : null}
        </span>
        {visible ? <Check aria-hidden className="text-muted-foreground" /> : null}
      </Button>
    );
  }
  return (
    <DropdownMenuCheckboxItem
      checked={visible}
      disabled={!ready || saving}
      onSelect={keepMenuOpen}
      onCheckedChange={change}
      className="flex-col items-start"
    >
      {label}
      {hint ? <span className="text-xs text-muted-foreground">{hint}</span> : null}
    </DropdownMenuCheckboxItem>
  );
}
