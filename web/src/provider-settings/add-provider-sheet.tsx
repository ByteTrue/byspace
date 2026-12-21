import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { SettingsCard } from "@/components/settings";
import {
  useAcpProviderCatalog,
  type AcpProviderCatalogItem,
} from "@/settings/use-acp-provider-catalog";
import { useProviderConfigActions } from "./internal/provider-config";
import { ProviderNotice } from "./internal/provider-notice";
import { CatalogAddedTag, CatalogAddingIndicator, ProviderRow } from "./internal/provider-row";
import { OVERLAY_SHEET_FRAME, type ProviderSheetFrame } from "./internal/sheet-frame";
import { Button } from "@/ui/button";
import { ExternalLink } from "lucide-react";
import { rankProviderCatalog } from "@/settings/provider-catalog-search";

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
    <div>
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
      <div className="flex flex-wrap gap-2 px-4 pb-2">
        <Button variant="link" size="xs" asChild>
          <a
            href={entry.installLink}
            target="_blank"
            rel="noreferrer"
            aria-label={t("settings.providers.catalog.installInstructionsFor", {
              provider: entry.title,
            })}
          >
            {t("settings.providers.catalog.installInstructions")}
            <ExternalLink data-icon="inline-end" />
          </a>
        </Button>
        {entry.updateLink ? (
          <Button variant="link" size="xs" asChild>
            <a
              href={entry.updateLink}
              target="_blank"
              rel="noreferrer"
              aria-label={t("settings.providers.catalog.updateInstructionsFor", {
                provider: entry.title,
              })}
            >
              {t("settings.providers.catalog.updateInstructions")}
              <ExternalLink data-icon="inline-end" />
            </a>
          </Button>
        ) : null}
      </div>
    </div>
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
  const { configuredIds, addingProviderId, add } = useProviderConfigActions(serverId);
  const [query, setQuery] = useState("");
  const [searchResetKey, setSearchResetKey] = useState(0);
  const sessionRef = useRef(0);

  const endSession = useCallback(() => {
    setQuery("");
    setSearchResetKey((key) => key + 1);
    sessionRef.current += 1;
  }, []);

  const handleClose = useCallback(() => {
    endSession();
    onClose();
  }, [endSession, onClose]);

  useEffect(() => {
    if (!visible) endSession();
  }, [endSession, visible]);

  const filtered = useMemo(() => {
    if (!configuredIds) return [];
    const available = catalog.filter((entry) => !configuredIds.has(entry.id));
    const trimmed = query.trim();
    if (!trimmed) return rankProviderCatalog(available, "");
    const normalized = trimmed.toLowerCase();
    return rankProviderCatalog(
      available.filter((entry) => {
        const summary = entry.summaryKey ? t(entry.summaryKey) : entry.description;
        return (
          entry.title.toLowerCase().includes(normalized) ||
          entry.id.toLowerCase().includes(normalized) ||
          summary.toLowerCase().includes(normalized)
        );
      }),
      trimmed,
    );
  }, [catalog, configuredIds, query, t]);

  const handleSelect = useCallback(
    (entry: AcpProviderCatalogItem) => {
      const startedIn = sessionRef.current;
      void add(entry).then((ok) => {
        if (!ok || sessionRef.current !== startedIn) return false;
        endSession();
        onClose();
        onAdded?.(entry.id);
        return true;
      });
    },
    [add, endSession, onAdded, onClose],
  );

  const header = useMemo<SheetHeader>(
    () => ({
      title: t("settings.providers.addSheet.title"),
      back: frame.returns ? { onPress: handleClose, label: t("common.actions.back") } : undefined,
      search: {
        onChange: setQuery,
        resetKey: searchResetKey,
        placeholder: t("settings.providers.catalog.searchPlaceholder"),
        testID: "add-provider-search",
      },
    }),
    [frame.returns, handleClose, searchResetKey, t],
  );
  const addedLabel = t("settings.providers.addSheet.added");

  return (
    <AdaptiveModalSheet
      header={header}
      visible={visible}
      onClose={handleClose}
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
              added={configuredIds?.has(entry.id) ?? false}
              adding={addingProviderId === entry.id}
              addedLabel={addedLabel}
              hint={entry.summaryKey ? t(entry.summaryKey) : entry.description}
              disabled={!configuredIds || addingProviderId !== null}
              onSelect={handleSelect}
            />
          ))}
        </SettingsCard>
      )}
    </AdaptiveModalSheet>
  );
}
