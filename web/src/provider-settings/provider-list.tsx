import { useCallback, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { SettingsAddRow, SettingsCard } from "@/components/settings";
import { useProvidersSnapshot } from "@/hooks/use-providers-snapshot";
import { resolveProviderLabel } from "@/utils/provider-definitions";
import { AddProviderSheet } from "./add-provider-sheet";
import type { ProviderEntry } from "./internal/provider-config";
import { ArrowUp, ArrowDown } from "lucide-react";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import type { MutableDaemonConfigPatch } from "@/protocol/messages";
import { useProviderAccess } from "./internal/use-provider-access";
import { Button } from "@/ui/button";
import { Switch } from "@/ui/switch";
import { Skeleton } from "@/ui/skeleton";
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
  const [addOpen, setAddOpen] = useState(false);
  const handleOpenAdd = useCallback(() => setAddOpen(true), []);
  const handleCloseAdd = useCallback(() => setAddOpen(false), []);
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

function RowControls({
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
  const toggle = useCallback(
    (enabled: boolean) => void save({ providers: { [id]: { enabled } } }),
    [id, save],
  );
  return (
    <div className="flex shrink-0 items-center gap-3 pr-3" aria-busy={busy}>
      <div className="flex flex-col">
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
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
          size="icon-sm"
          aria-label={t("settings.providers.list.down", { name })}
          className="aria-disabled:opacity-40"
          aria-disabled={busy || index === rows.length - 1}
          onClick={down}
        >
          <ArrowDown />
        </Button>
      </div>
      <Switch
        size="sm"
        checked={entry.enabled}
        aria-label={t("settings.providers.list.toggle", { name })}
        className="aria-disabled:opacity-50"
        aria-disabled={busy}
        onCheckedChange={toggle}
        data-testid={`provider-toggle-${id}`}
      />
    </div>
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

  return (
    <div
      role="listitem"
      aria-current={selected ? "page" : undefined}
      className="relative flex items-center"
    >
      {selected && (
        <span className="pointer-events-none absolute inset-y-2 start-0 w-0.5 bg-foreground" />
      )}
      <div className="min-w-0 flex-1 [&>button]:flex-nowrap [&>button]:whitespace-normal">
        <ProviderRow
          serverId={serverId}
          provider={entry.provider}
          label={label}
          hint={summary.tone !== "danger" ? summary.text : undefined}
          error={summary.tone === "danger" ? summary.text : null}
          muted={!entry.enabled || entry.status === "unavailable"}
          onPress={handlePress}
          accessibilityLabel={t("settings.providers.providerDetails", { name: label })}
          testID={`provider-row-${entry.provider}`}
        />
      </div>
      <ProviderControls serverId={serverId} entry={entry} label={label} onSetup={onSelect} />
      {save ? (
        <RowControls
          entry={entry}
          rows={rows}
          index={index}
          order={order}
          busy={busy}
          save={save}
        />
      ) : null}
    </div>
  );
}
