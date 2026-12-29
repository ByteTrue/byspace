import { useCallback, useMemo, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { SettingsAddRow, SettingsCard } from "@/components/settings";
import { useProvidersSnapshot } from "@/hooks/use-providers-snapshot";
import { resolveProviderLabel } from "@/utils/provider-definitions";
import { AddProviderSheet } from "./add-provider-sheet";
import type { ProviderEntry } from "./internal/provider-config";
import { ProviderNotice } from "./internal/provider-notice";
import { ProviderRefreshButton, type ProviderRefresh } from "./internal/provider-refresh";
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
export function ProviderList({
  serverId,
  onSelectProvider,
  selectedProviderId,
  addSheetFrame,
}: ProviderListProps) {
  const { t } = useTranslation();
  const { entries, isLoading, error } = useProvidersSnapshot(serverId);
  const [addOpen, setAddOpen] = useState(false);

  const handleOpenAdd = useCallback(() => setAddOpen(true), []);
  const handleCloseAdd = useCallback(() => setAddOpen(false), []);

  let body: ReactNode;
  if (isLoading && !entries) {
    body = <ProviderNotice message={t("settings.providers.loading")} />;
  } else if (error && (!entries || entries.length === 0)) {
    body = <ProviderNotice message={t("settings.providers.unableToLoad")} />;
  } else {
    const list = entries ?? [];
    body = (
      <div data-testid="host-page-providers-card">
        <SettingsCard testID="provider-list">
          {list.map((entry) => (
            <ConfiguredProviderRow
              key={entry.provider}
              serverId={serverId}
              entry={entry}
              entries={entries}
              selected={entry.provider === selectedProviderId}
              onSelect={onSelectProvider}
            />
          ))}
          <SettingsAddRow
            label={t("settings.providers.list.addProvider")}
            onPress={handleOpenAdd}
            testID="providers-add"
          />
        </SettingsCard>
      </div>
    );
  }

  return (
    <>
      {body}
      <AddProviderSheet
        serverId={serverId}
        visible={addOpen}
        onClose={handleCloseAdd}
        onAdded={onSelectProvider}
        frame={addSheetFrame}
      />
    </>
  );
}

/** The refresh-all icon button for a surface's header when it hosts `ProviderList`. */
export function useProviderListRefresh(serverId: string): ProviderRefresh {
  const { entries, isRefreshing, refresh } = useProvidersSnapshot(serverId);
  const checkedAt = useMemo(() => {
    let latest: string | undefined;
    for (const entry of entries ?? []) {
      if (entry.fetchedAt && (!latest || entry.fetchedAt > latest)) latest = entry.fetchedAt;
    }
    return latest;
  }, [entries]);
  const run = useCallback(() => {
    void refresh();
  }, [refresh]);
  return useMemo(() => ({ checkedAt, busy: isRefreshing, run }), [checkedAt, isRefreshing, run]);
}

export { ProviderRefreshButton };

interface ConfiguredProviderRowProps {
  serverId: string;
  entry: ProviderEntry;
  entries: ProviderEntry[] | undefined;
  onSelect: (providerId: string) => void;
  selected: boolean;
}

function ConfiguredProviderRow({
  serverId,
  entry,
  entries,
  onSelect,
  selected,
}: ConfiguredProviderRowProps) {
  const { t } = useTranslation();
  const label = resolveProviderLabel(entry.provider, entries);
  const summary = readRowSummary({ entry, t });
  const handlePress = useCallback(() => onSelect(entry.provider), [entry.provider, onSelect]);

  return (
    <div role="listitem" aria-current={selected ? "page" : undefined} className="relative">
      {selected && (
        <span className="pointer-events-none absolute inset-y-2 start-0 w-0.5 bg-foreground" />
      )}
      <ProviderRow
        serverId={serverId}
        provider={entry.provider}
        label={label}
        hint={summary.tone === "muted" ? summary.text : undefined}
        error={summary.tone === "danger" ? summary.text : null}
        muted={!entry.enabled || entry.status === "unavailable"}
        onPress={handlePress}
        accessibilityLabel={t("settings.providers.providerDetails", { name: label })}
        testID={`provider-row-${entry.provider}`}
      />
    </div>
  );
}
