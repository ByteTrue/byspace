import { useCallback, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { cn } from "cn";
import { SettingsAddRow, SettingsCard } from "@/components/settings";
import { useProvidersSnapshot } from "@/hooks/use-providers-snapshot";
import { resolveProviderLabel } from "@/utils/provider-definitions";
import { AddProviderSheet } from "./add-provider-sheet";
import type { ProviderEntry } from "./internal/provider-config";
import { ArrowDown, ArrowUp, ChevronRight, Plus } from "lucide-react";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import type { MutableDaemonConfigPatch } from "@/protocol/messages";
import { useProviderAccess } from "./internal/use-provider-access";
import { Button } from "@/ui/button";
import { Switch } from "@/ui/switch";
import { Skeleton } from "@/ui/skeleton";
import { ICON_SIZE } from "@/styles/theme";
import { moveProvider, orderedProviders } from "./internal/provider-order";
import { useToast } from "@/contexts/toast-context";
import { ProviderRefreshButton, type ProviderRefresh } from "./internal/provider-refresh";
import { ProviderControls } from "./internal/provider-controls";
import { ProviderRow } from "./internal/provider-row";
import { readRowSummary } from "./internal/row-summary";
import type { ProviderSheetFrame } from "./internal/sheet-frame";

interface ProviderListProps {
  serverId: string;
  onSelectProvider: (providerId: string) => void;
  selectedProviderId?: string;
  addSheetFrame?: ProviderSheetFrame;
  /** Controlled open state for the Add provider sheet when triggered from a section header. */
  addOpen?: boolean;
  onAddOpenChange?: (open: boolean) => void;
}

/**
 * The configured providers card, with "+ Add provider" as its last row. Used on Settings -> Host ->
 * Providers and on the onboarding setup step; the caller decides whether selecting a row navigates
 * to the detail page or opens the detail sheet.
 */
export function ProviderList(props: ProviderListProps) {
  return <HostProviderList key={props.serverId} {...props} />;
}

function useProviderRows(serverId: string) {
  const { connected, readable, denied, manageable } = useProviderAccess(serverId);
  const { config, patchConfig, readError, refetchConfig } = useDaemonConfig(
    readable ? serverId : null,
  );
  const { entries, error, refresh, isRefreshing } = useProvidersSnapshot(
    readable ? serverId : null,
  );
  const [busy, setBusy] = useState(false);
  const writing = useRef(false);
  const [failure, setFailure] = useState(false);
  const [announcement, setAnnouncement] = useState("");
  const editable = manageable && !!config && !readError;
  const order = useMemo(() => config?.providerOrder ?? [], [config]);
  const rows = useMemo(() => orderedProviders(entries ?? [], order), [entries, order]);
  const save = useCallback(
    async (patch: MutableDaemonConfigPatch, message = "") => {
      if (!editable || writing.current) return;
      writing.current = true;
      setBusy(true);
      setFailure(false);
      setAnnouncement("");
      try {
        await patchConfig(patch);
        setAnnouncement(message);
      } catch {
        setFailure(true);
      } finally {
        writing.current = false;
        setBusy(false);
      }
    },
    [editable, patchConfig],
  );
  const retry = useCallback(() => {
    setFailure(false);
    void Promise.all([refetchConfig(), refresh()]).catch(() => setFailure(true));
  }, [refetchConfig, refresh]);

  const failed = Boolean(error || readError || denied);
  const loading = connected && !failed && !entries;
  return {
    connected,
    readable,
    failed,
    loading,
    entries,
    rows,
    editable,
    save,
    credentials: config?.providerCredentials,
    order,
    busy,
    failure,
    announcement,
    retry,
    isRefreshing,
  };
}

function HostProviderList({
  serverId,
  onSelectProvider,
  selectedProviderId,
  addSheetFrame,
  addOpen: controlledAddOpen,
  onAddOpenChange,
}: ProviderListProps) {
  const { t } = useTranslation();
  const {
    connected,
    readable,
    failed,
    loading,
    entries,
    rows,
    editable,
    save,
    credentials,
    order,
    busy,
    failure,
    announcement,
    retry,
    isRefreshing,
  } = useProviderRows(serverId);
  const [uncontrolledAddOpen, setUncontrolledAddOpen] = useState(false);
  const addOpen = controlledAddOpen ?? uncontrolledAddOpen;
  const setAddOpen = useCallback(
    (next: boolean) => {
      if (onAddOpenChange) {
        onAddOpenChange(next);
        return;
      }
      setUncontrolledAddOpen(next);
    },
    [onAddOpenChange],
  );
  const handleOpenAdd = useCallback(() => setAddOpen(true), [setAddOpen]);
  const handleCloseAdd = useCallback(() => setAddOpen(false), [setAddOpen]);
  return (
    <div data-testid="host-page-providers-card">
      {failure ? (
        <div role="alert" className="text-xs text-destructive" data-testid="provider-write-error">
          {t("settings.providers.updateErrorTitle")}
        </div>
      ) : null}
      <div role="status" className="sr-only">
        {busy ? t("settings.providers.list.saving") : announcement}
      </div>
      <SettingsCard testID="provider-list">
        {!connected || failed ? (
          <div role="alert" className="flex items-center justify-between px-4 py-3 text-sm">
            {t(
              !connected
                ? "workspace.terminal.hostDisconnected"
                : "settings.providers.unableToLoad",
            )}
            {readable ? (
              <Button variant="outline" size="sm" disabled={isRefreshing} onClick={retry}>
                {t("settings.providers.list.retry")}
              </Button>
            ) : null}
          </div>
        ) : null}
        {loading ? (
          <div role="status" className="space-y-2 p-2">
            <span className="sr-only">{t("settings.providers.loading")}</span>
            {[0, 1, 2, 3].map((key) => (
              <Skeleton key={key} className="h-14" aria-hidden />
            ))}
          </div>
        ) : null}
        {readable && !failed && entries?.length === 0 ? (
          <div role="status" className="px-4 py-3 text-sm">
            {t("settings.providers.list.empty")}
          </div>
        ) : null}
        {readable &&
          !failed &&
          rows.map((entry, index) => (
            <ConfiguredProviderRow
              key={entry.provider}
              serverId={serverId}
              entry={entry}
              needsKey={Boolean(
                credentials?.[entry.provider]?.required && !credentials[entry.provider].present,
              )}
              selected={entry.provider === selectedProviderId}
              onSelect={onSelectProvider}
              rows={rows}
              index={index}
              order={order}
              busy={busy}
              save={editable ? save : undefined}
            />
          ))}
        {editable ? (
          <SettingsAddRow
            label={t("settings.providers.list.addProvider")}
            onPress={handleOpenAdd}
            disabled={busy}
            testID="providers-add"
          />
        ) : null}
      </SettingsCard>
      {editable && addOpen ? (
        <AddProviderSheet
          serverId={serverId}
          visible
          onClose={handleCloseAdd}
          onAdded={onSelectProvider}
          frame={addSheetFrame}
        />
      ) : null}
    </div>
  );
}

const REVEAL_ON_HOVER_FOCUS_OR_TOUCH =
  "opacity-0 transition-opacity group-hover/provider-row:opacity-100 group-focus-within/provider-row:opacity-100 focus-within:opacity-100 max-md:opacity-100 [@media(hover:none)]:opacity-100 has-[[aria-expanded=true]]:opacity-100";

function RowReorderControls({
  entry,
  rows,
  index,
  order,
  busy,
  save,
}: {
  entry: ProviderEntry;
  rows: ProviderEntry[];
  index: number;
  order: string[];
  busy: boolean;
  save: (patch: MutableDaemonConfigPatch, message?: string) => Promise<void>;
}) {
  const { t } = useTranslation();
  const id = entry.provider;
  const name = resolveProviderLabel(id, rows);
  const move = useCallback(
    (delta: number) => {
      const providerOrder = moveProvider(rows, order, id, delta);
      if (providerOrder)
        void save(
          { providerOrder },
          t("settings.providers.list.moved", { name, position: index + delta + 1 }),
        );
    },
    [id, index, name, order, rows, save, t],
  );
  const up = useCallback(() => move(-1), [move]);
  const down = useCallback(() => move(1), [move]);
  return (
    <div
      className={cn("flex shrink-0 items-center gap-0.5", REVEAL_ON_HOVER_FOCUS_OR_TOUCH)}
      aria-busy={busy}
      data-testid={`provider-reorder-${id}`}
    >
      <Button
        type="button"
        variant="ghost"
        size="icon-xs"
        aria-label={t("settings.providers.list.up", { name })}
        className="aria-disabled:opacity-40"
        aria-disabled={busy || index === 0}
        onClick={up}
      >
        <ArrowUp />
      </Button>
      <Button
        type="button"
        variant="ghost"
        size="icon-xs"
        aria-label={t("settings.providers.list.down", { name })}
        className="aria-disabled:opacity-40"
        aria-disabled={busy || index === rows.length - 1}
        onClick={down}
      >
        <ArrowDown />
      </Button>
    </div>
  );
}

/** Header "Add provider" button paired with `ProviderRefreshButton` on the Providers page. */
export function ProviderHeaderAddButton({
  serverId,
  onPress,
  iconOnly = false,
}: {
  serverId: string;
  onPress: () => void;
  iconOnly?: boolean;
}) {
  const { t } = useTranslation();
  const { readable, manageable } = useProviderAccess(serverId);
  const { config, readError } = useDaemonConfig(readable ? serverId : null);
  if (!manageable || !config || readError) return null;
  const label = t("settings.providers.list.addProvider");
  if (iconOnly) {
    return (
      <Button
        type="button"
        variant="ghost"
        size="icon-sm"
        onClick={onPress}
        aria-label={label}
        data-testid="providers-header-add"
      >
        <Plus />
      </Button>
    );
  }
  return (
    <Button
      type="button"
      variant="secondary"
      size="sm"
      onClick={onPress}
      data-testid="providers-header-add"
    >
      <Plus data-icon="inline-start" />
      {label}
    </Button>
  );
}

/** The refresh-all icon button for a surface's header when it hosts `ProviderList`. */
export function useProviderListRefresh(serverId: string): ProviderRefresh {
  const toast = useToast();
  const { t } = useTranslation();
  const { readable } = useProviderAccess(serverId);
  const { entries, isRefreshing, refresh } = useProvidersSnapshot(readable ? serverId : null);
  const checkedAt = useMemo(() => {
    let latest: string | undefined;
    for (const entry of entries ?? []) {
      if (entry.fetchedAt && (!latest || entry.fetchedAt > latest)) latest = entry.fetchedAt;
    }
    return latest;
  }, [entries]);
  const run = useCallback(() => {
    if (!readable) return;
    void refresh().catch(() => toast.error(t("settings.providers.unableToLoad")));
  }, [readable, refresh, t, toast]);
  return useMemo(() => ({ checkedAt, busy: isRefreshing, run }), [checkedAt, isRefreshing, run]);
}

export { ProviderRefreshButton };

interface ConfiguredProviderRowProps {
  serverId: string;
  entry: ProviderEntry;
  onSelect: (providerId: string) => void;
  selected: boolean;
  needsKey: boolean;
  rows: ProviderEntry[];
  index: number;
  order: string[];
  busy: boolean;
  save?: (patch: MutableDaemonConfigPatch, message?: string) => Promise<void>;
}

function ConfiguredProviderRow({
  serverId,
  entry,
  onSelect,
  selected,
  needsKey,
  rows,
  index,
  order,
  busy,
  save,
}: ConfiguredProviderRowProps) {
  const { t } = useTranslation();
  const label = resolveProviderLabel(entry.provider, rows);
  const summary =
    needsKey && entry.enabled
      ? { tone: "danger", text: t("settings.providers.credential.required") }
      : readRowSummary({ entry, t });
  const handlePress = useCallback(() => onSelect(entry.provider), [entry.provider, onSelect]);
  const handleToggle = useCallback(
    (enabled: boolean) => void save?.({ providers: { [entry.provider]: { enabled } } }),
    [entry.provider, save],
  );
  // Unavailable ("Not installed") enabled providers have nothing to toggle; reserve the switch
  // column width so the overflow menu and trailing chevron stay aligned across every row.
  const canToggle = Boolean(save) && !(entry.enabled && entry.status === "unavailable");

  return (
    <div
      role="listitem"
      aria-current={selected ? "page" : undefined}
      className={cn(
        "group/provider-row relative flex items-center transition-colors hover:bg-muted/50",
        selected && "bg-muted/40",
      )}
    >
      {selected ? (
        <span className="pointer-events-none absolute inset-y-2 start-0 w-0.5 bg-foreground" />
      ) : null}
      <div className="min-w-0 flex-1 [&>button]:flex-nowrap [&>button]:whitespace-normal [&>button]:hover:bg-transparent">
        <ProviderRow
          serverId={serverId}
          provider={entry.provider}
          label={label}
          hint={summary.tone !== "danger" ? summary.text : undefined}
          error={summary.tone === "danger" ? summary.text : null}
          muted={!entry.enabled || entry.status === "unavailable"}
          link={false}
          onPress={handlePress}
          accessibilityLabel={t("settings.providers.providerDetails", { name: label })}
          testID={`provider-row-${entry.provider}`}
        />
      </div>
      <div className="flex shrink-0 items-center gap-1.5 pr-4">
        {save ? (
          <RowReorderControls
            entry={entry}
            rows={rows}
            index={index}
            order={order}
            busy={busy}
            save={save}
          />
        ) : null}
        <div
          className={cn("flex shrink-0 items-center", REVEAL_ON_HOVER_FOCUS_OR_TOUCH)}
          data-testid={`provider-menu-slot-${entry.provider}`}
        >
          <ProviderControls serverId={serverId} entry={entry} label={label} onSetup={onSelect} />
        </div>
        <div
          className="flex w-6 shrink-0 items-center justify-center"
          data-testid={`provider-switch-slot-${entry.provider}`}
        >
          {canToggle ? (
            <Switch
              size="sm"
              checked={entry.enabled}
              aria-label={t("settings.providers.list.toggle", { name: label })}
              className="aria-disabled:opacity-50"
              aria-disabled={busy}
              onCheckedChange={handleToggle}
              data-testid={`provider-toggle-${entry.provider}`}
            />
          ) : (
            <span aria-hidden="true" className="inline-block h-[14px] w-6 shrink-0" />
          )}
        </div>
        <ChevronRight
          size={ICON_SIZE.sm}
          aria-hidden="true"
          className="ml-0.5 shrink-0 text-muted-foreground transition-colors group-hover/provider-row:text-foreground"
        />
      </div>
    </div>
  );
}
