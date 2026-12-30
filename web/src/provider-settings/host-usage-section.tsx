import { useAppSettings } from "@/hooks/use-settings";
import { useMutation } from "@tanstack/react-query";
import { ToggleGroup, ToggleGroupItem } from "@/ui/toggle-group";
import { SettingsSwitch, SettingsRow } from "@/components/settings";
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent,
  type ReactNode,
} from "react";
import { Check, ChevronLeft, ChevronRight, Gauge, RefreshCw, Settings } from "lucide-react";
import { useTranslation } from "react-i18next";
import { SettingsSection } from "@/components/settings";
import { useIsCompactFormFactor } from "@/constants/layout";
import { Button } from "@/ui/button";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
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
          <UsageOptions serverId={serverId} state={state} />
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

interface UsageHostChoice {
  hosts: readonly { serverId: string; label: string }[];
  selected: string;
  select: (serverId: string) => void;
}

/** Shared report preferences: host choice is an option, not a full-width field. */
export function UsageOptions({
  serverId,
  state,
  hostChoice,
}: {
  serverId: string;
  state: UsageView;
  hostChoice?: UsageHostChoice;
}) {
  const { t } = useTranslation();
  const compact = useIsCompactFormFactor();
  const [page, setPage] = useState<"host" | "sources" | null>(null);
  const [sheetOpen, setSheetOpen] = useState(false);
  const hostTriggerRef = useRef<HTMLButtonElement>(null);
  const sourceTriggerRef = useRef<HTMLButtonElement>(null);
  const backRef = useRef<HTMLButtonElement>(null);
  const lastPage = useRef<"host" | "sources">("sources");
  const openHosts = useCallback(() => {
    lastPage.current = "host";
    setPage("host");
  }, []);
  const openSources = useCallback(() => {
    lastPage.current = "sources";
    setPage("sources");
  }, []);
  const closePage = useCallback(() => setPage(null), []);
  const onSheetOpenChange = useCallback((open: boolean) => {
    setSheetOpen(open);
    if (!open) setPage(null);
  }, []);
  const selectHost = useCallback(
    (event: MouseEvent<HTMLButtonElement>) => {
      hostChoice?.select(event.currentTarget.value);
      onSheetOpenChange(false);
    },
    [hostChoice, onSheetOpenChange],
  );
  useEffect(() => {
    if (!sheetOpen) return;
    const menuTrigger =
      lastPage.current === "host" ? hostTriggerRef.current : sourceTriggerRef.current;
    (page ? backRef.current : menuTrigger)?.focus();
  }, [page, sheetOpen]);
  const visibility = useSetUsageVisibility(serverId);
  const sources = state.sources
    .filter(({ canShow }) => canShow)
    .sort((a, b) => a.report.displayName.localeCompare(b.report.displayName));
  const shown = sources.filter((source) => source.visible).length;
  const summary = t("usage.sourcesCount", { shown, total: sources.length });
  const hostLabel = hostChoice?.hosts.find((host) => host.serverId === hostChoice.selected)?.label;
  const hostTitle = t("settings.providers.detail.accountHost");
  const trigger = (
    <Button
      variant="ghost"
      size="icon-sm"
      aria-label={t("usage.options")}
      title={t("usage.options")}
      data-testid="usage-options-menu"
    >
      <Settings />
    </Button>
  );
  const error = visibility.isError ? (
    <p role="alert" className="px-2 text-sm text-destructive">
      {t("settings.providers.detail.accountVisibilityFailed")}
    </p>
  ) : null;
  const sourceOptions = sources.map((source) => (
    <UsageSourceOption
      key={source.report.id}
      source={source}
      compact={compact}
      saving={visibility.isPending}
      onChange={visibility.mutate}
    />
  ));
  let sheetPage: ReactNode = (
    <>
      {hostChoice ? (
        <Button
          variant="ghost"
          ref={hostTriggerRef}
          className="w-full justify-start"
          data-testid="usage-options-host"
          onClick={openHosts}
        >
          {hostTitle}
          <span className="ml-auto truncate text-muted-foreground">{hostLabel}</span>
          <ChevronRight />
        </Button>
      ) : null}
      {sources.length ? (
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
      ) : null}
      <UsageDisplayFields />
    </>
  );
  if (page === "host" && hostChoice) {
    sheetPage = (
      <div role="radiogroup" aria-label={hostTitle}>
        {hostChoice.hosts.map((host) => (
          <Button
            key={host.serverId}
            variant="ghost"
            role="radio"
            aria-checked={host.serverId === hostChoice.selected}
            data-testid={"usage-options-host-" + host.serverId}
            className="min-h-11 w-full justify-start"
            value={host.serverId}
            onClick={selectHost}
          >
            <span className="min-w-0 flex-1 truncate text-left">{host.label}</span>
            {host.serverId === hostChoice.selected ? <Check aria-hidden /> : null}
          </Button>
        ))}
      </div>
    );
  } else if (page === "sources") {
    sheetPage = sourceOptions;
  }
  if (compact) {
    return (
      <Sheet open={sheetOpen} onOpenChange={onSheetOpenChange}>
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
            {page ? (
              <Button
                variant="ghost"
                size="icon-sm"
                ref={backRef}
                aria-label={t("common.actions.back")}
                onClick={closePage}
              >
                <ChevronLeft />
              </Button>
            ) : null}
            <SheetTitle>
              {page === "host"
                ? hostTitle
                : t(page === "sources" ? "usage.sources" : "usage.options")}
            </SheetTitle>
          </SheetHeader>
          <div className="overflow-y-auto p-2">
            {sheetPage}
            {error}
          </div>
        </SheetContent>
      </Sheet>
    );
  }
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>{trigger}</DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-[340px] max-w-[calc(100vw-2rem)]">
        {hostChoice ? (
          <DropdownMenuSub>
            <DropdownMenuSubTrigger data-testid="usage-options-host">
              {hostTitle}
              <span className="ml-auto mr-2 truncate text-muted-foreground">{hostLabel}</span>
            </DropdownMenuSubTrigger>
            <DropdownMenuSubContent className="max-h-80 w-56 overflow-y-auto">
              <DropdownMenuRadioGroup value={hostChoice.selected} onValueChange={hostChoice.select}>
                {hostChoice.hosts.map((host) => (
                  <DropdownMenuRadioItem
                    key={host.serverId}
                    value={host.serverId}
                    data-testid={"usage-options-host-" + host.serverId}
                  >
                    {host.label}
                  </DropdownMenuRadioItem>
                ))}
              </DropdownMenuRadioGroup>
            </DropdownMenuSubContent>
          </DropdownMenuSub>
        ) : null}
        {sources.length ? (
          <DropdownMenuSub>
            <DropdownMenuSubTrigger>
              {t("usage.sources")}
              <span className="ml-auto mr-2 text-muted-foreground">{summary}</span>
            </DropdownMenuSubTrigger>
            <DropdownMenuSubContent className="max-h-80 w-56 overflow-y-auto">
              {sourceOptions}
              {error}
            </DropdownMenuSubContent>
          </DropdownMenuSub>
        ) : null}
        <UsageDisplayFields />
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

function UsageDisplayFields() {
  const { t } = useTranslation();
  const { settings, updateSettings, isLoading } = useAppSettings();
  const { mutate, isPending, isError } = useMutation({ mutationFn: updateSettings });
  const setVisible = useCallback(
    (showUsageInSidebar: boolean) => mutate({ showUsageInSidebar }),
    [mutate],
  );
  const setPercentages = useCallback(
    (value: string) => {
      if (value === "used" || value === "remaining") mutate({ usagePercentages: value });
    },
    [mutate],
  );
  return (
    <div className="divide-y [&:not(:first-child)]:border-t" data-testid="usage-options-fields">
      <SettingsSwitch
        label={t("usage.sidebarSummary")}
        hint={t("usage.sidebarSummaryHint")}
        value={settings.showUsageInSidebar}
        onValueChange={setVisible}
        disabled={isLoading || isPending}
        testID="usage-show-in-sidebar"
      />
      <SettingsRow label={t("usage.percentages")}>
        <ToggleGroup
          data-testid="usage-display-as"
          aria-label={t("usage.percentages")}
          type="single"
          size="sm"
          value={settings.usagePercentages}
          disabled={isLoading || isPending}
          onValueChange={setPercentages}
          className="rounded-full bg-muted p-1"
        >
          <ToggleGroupItem
            data-testid="usage-display-used"
            className="rounded-full data-[state=on]:bg-background"
            value="used"
          >
            {t("usage.usedPercent")}
          </ToggleGroupItem>
          <ToggleGroupItem
            data-testid="usage-display-remaining"
            className="rounded-full data-[state=on]:bg-background"
            value="remaining"
          >
            {t("usage.remainingPercent")}
          </ToggleGroupItem>
        </ToggleGroup>
      </SettingsRow>
      {isError ? (
        <p role="alert" className="p-2 text-sm text-destructive">
          {t("settings.providers.detail.accountVisibilityFailed")}
        </p>
      ) : null}
    </div>
  );
}
