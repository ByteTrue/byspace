import { useCallback, useEffect, useMemo, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { SettingsCard } from "@/components/settings";
import {
  useAcpProviderCatalog,
  type AcpProviderCatalogItem,
} from "@/settings/use-acp-provider-catalog";
import { useProvidersSnapshot } from "@/hooks/use-providers-snapshot";
import { useProviderConfigActions } from "./internal/provider-config";
import { ProviderNotice } from "./internal/provider-notice";
import { CatalogAddedTag, CatalogAddingIndicator, ProviderRow } from "./internal/provider-row";
import { OVERLAY_SHEET_FRAME, type ProviderSheetFrame } from "./internal/sheet-frame";

function CatalogProviderRowItem({
  serverId,
  entry,
  added,
  adding,
  addedLabel,
  hint,
  disabled,
  onSelect,
}: {
  serverId: string;
  entry: AcpProviderCatalogItem;
  added: boolean;
  adding: boolean;
  addedLabel: string;
  hint: string;
  disabled: boolean;
  onSelect: (entry: AcpProviderCatalogItem) => void;
}) {
  const { t } = useTranslation();
  const right = useMemo<ReactNode>(() => {
    if (adding) {
      return <CatalogAddingIndicator />;
    }
    if (added) {
      return <CatalogAddedTag label={addedLabel} />;
    }
    return undefined;
  }, [added, addedLabel, adding]);
  const handlePress = useCallback(() => {
    onSelect(entry);
  }, [entry, onSelect]);

  return (
    <ProviderRow
      serverId={serverId}
      provider={entry.id}
      label={entry.title}
      hint={hint}
      muted={added}
      link={!added && !adding}
      right={right}
      disabled={disabled}
      onPress={handlePress}
      accessibilityLabel={
        added
          ? t("settings.providers.providerDetails", { name: entry.title })
          : t("providerCatalog.actions.addProvider", { provider: entry.title })
      }
      testID={`catalog-provider-${entry.id}`}
    />
  );
}

/**
 * The catalog picker: a searchable sheet of ACP agents that can be added to this host. Adding an
 * entry hands off to `onAdded` so the caller can open its detail view.
 */
export function AddProviderSheet({
  serverId,
  visible,
  onClose,
  onAdded,
  frame = OVERLAY_SHEET_FRAME,
}: {
  serverId: string;
  visible: boolean;
  onClose: () => void;
  onAdded?: (providerId: string) => void;
  frame?: ProviderSheetFrame;
}) {
  const { t } = useTranslation();
  const { entries: catalog } = useAcpProviderCatalog();
  const { entries: configured } = useProvidersSnapshot(serverId);
  const { addingProviderId, add } = useProviderConfigActions(serverId);
  const [query, setQuery] = useState("");
  const [searchResetKey, setSearchResetKey] = useState(0);

  useEffect(() => {
    if (!visible) {
      setQuery("");
      setSearchResetKey((key) => key + 1);
    }
  }, [visible]);

  const configuredIds = useMemo(
    () => new Set((configured ?? []).map((entry) => entry.provider)),
    [configured],
  );

  const filtered = useMemo(() => {
    const trimmed = query.trim().toLowerCase();
    if (!trimmed) return catalog;
    return catalog.filter((entry) => {
      const summary = entry.summaryKey ? t(entry.summaryKey) : entry.description;
      return (
        entry.title.toLowerCase().includes(trimmed) ||
        entry.id.toLowerCase().includes(trimmed) ||
        summary.toLowerCase().includes(trimmed)
      );
    });
  }, [catalog, query, t]);

  const handleSelect = useCallback(
    (entry: AcpProviderCatalogItem) => {
      if (configuredIds.has(entry.id)) {
        onClose();
        onAdded?.(entry.id);
        return;
      }
      void add(entry).then((ok) => {
        if (ok) {
          onClose();
          onAdded?.(entry.id);
        }
        return null;
      });
    },
    [add, configuredIds, onAdded, onClose],
  );

  const header = useMemo<SheetHeader>(
    () => ({
      title: t("settings.providers.addSheet.title"),
      ...(frame.returns ? { back: { onPress: onClose, label: t("common.actions.back") } } : {}),
      search: {
        onChange: setQuery,
        resetKey: searchResetKey,
        placeholder: t("settings.providers.catalog.searchPlaceholder"),
        testID: "add-provider-search",
      },
    }),
    [frame.returns, onClose, searchResetKey, t],
  );
  const addedLabel = t("settings.providers.addSheet.added");

  return (
    <AdaptiveModalSheet
      header={header}
      visible={visible}
      onClose={onClose}
      desktopMaxWidth={frame.desktopMaxWidth ?? 520}
      desktopHeight={frame.desktopHeight ?? 480}
      snapPoints={frame.snapPoints}
      showCloseButton={!frame.returns}
      testID="add-provider-sheet"
    >
      {filtered.length === 0 ? (
        <ProviderNotice
          message={t("settings.providers.catalog.noMatches")}
          testID="add-provider-empty"
        />
      ) : (
        <SettingsCard>
          {filtered.map((entry) => (
            <CatalogProviderRowItem
              key={entry.id}
              serverId={serverId}
              entry={entry}
              added={configuredIds.has(entry.id)}
              adding={addingProviderId === entry.id}
              addedLabel={addedLabel}
              hint={entry.summaryKey ? t(entry.summaryKey) : entry.description}
              disabled={addingProviderId !== null}
              onSelect={handleSelect}
            />
          ))}
        </SettingsCard>
      )}
    </AdaptiveModalSheet>
  );
}
