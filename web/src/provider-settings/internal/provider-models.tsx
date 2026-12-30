import { Plus, Trash2 } from "lucide-react";
import {
  useCallback,
  useEffect,
  useMemo,
  useState,
  type ChangeEvent,
  type KeyboardEvent,
  type ReactNode,
} from "react";
import { useTranslation } from "react-i18next";
import { cn } from "cn";
import type { AgentModelDefinition } from "@/protocol/agent-types";
import type { ProviderOverrideModel } from "@/protocol/provider-config";
import { compareMatchScores, scoreTextFields } from "@/protocol/search/text-match";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { SettingsCard, SettingsRow, SettingsSection } from "@/components/settings";
import { showAlert } from "@/platform/alert";
import { Button } from "@/ui/button";
import { Checkbox } from "@/ui/checkbox";
import { Input } from "@/ui/input";
import { Spinner } from "@/ui/spinner";
import { SearchField } from "@/widgets/search-field";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { filterSelectableModels } from "@/provider-selection/model-catalog";
import type { ProviderEntry } from "./provider-config";
import { ProviderRefreshButton, useCheckedLabel, type ProviderRefresh } from "./provider-refresh";
import { arrangeShownFirst, countShownModels, unavailableShownModels } from "./shown-models";
import { useShownModelsEditor, type ShownModelsEditor } from "./use-shown-models";

function rankModels<T>(items: T[], query: string, fields: (item: T) => string[]): T[] {
  if (!query) return items;
  const scored = items
    .map((item) => ({ item, score: scoreTextFields(query, fields(item)) }))
    .filter(
      (entry): entry is { item: T; score: NonNullable<typeof entry.score> } => entry.score !== null,
    );
  scored.sort((a, b) => compareMatchScores(a.score, b.score));
  return scored.map((entry) => entry.item);
}

/**
 * A provider's models: search, the ones it reports, and the ones added by hand. The caller decides
 * whether it appears and whether the provider's own models are listed.
 */
export function ProviderModels({
  serverId,
  entry,
  refresh,
}: {
  serverId: string;
  entry: ProviderEntry;
  /**
   * Lists the models the provider reports, with search and the way to ask for them again. Null for
   * a provider that is not running, which reports none.
   */
  refresh: ProviderRefresh | null;
}) {
  const { t } = useTranslation();
  const provider = entry.provider;
  const discovered = refresh !== null;
  const { config, patchConfig } = useDaemonConfig(serverId);
  const [query, setQuery] = useState("");
  const [addSheetOpen, setAddSheetOpen] = useState(false);
  const [deletingModelId, setDeletingModelId] = useState<string | null>(null);

  const additionalModels = useMemo(
    () => config?.providers?.[provider]?.additionalModels ?? [],
    [config?.providers, provider],
  );
  const loading = entry.status === "loading";
  const discoveredModels = useMemo(
    () => filterSelectableModels(entry.models ?? null) ?? [],
    [entry.models],
  );

  const q = discovered ? query.trim() : "";

  const curating = discovered && config !== null && !entry.modelsStale && entry.status === "ready";
  const shownEditor = useShownModelsEditor({ provider, config, patchConfig });
  const arrangementKey = `${q === "" ? "browse" : "search"}:${curating}:${shownEditor.revision}`;
  const [arrangement, setArrangement] = useState({
    key: arrangementKey,
    shownModels: shownEditor.shownModels,
  });
  if (arrangement.key !== arrangementKey) {
    setArrangement({ key: arrangementKey, shownModels: shownEditor.shownModels });
  }
  const filteredDiscovered = useMemo(
    () =>
      q === "" && curating
        ? arrangeShownFirst(discoveredModels, arrangement.shownModels)
        : rankModels(discoveredModels, q, (m) => [m.label, m.id, m.description ?? ""]),
    [arrangement.shownModels, curating, discoveredModels, q],
  );
  const filteredCustom = useMemo(
    () => rankModels(additionalModels, q, (m) => [m.label, m.id]),
    [additionalModels, q],
  );

  const handleOpenAddSheet = useCallback(() => setAddSheetOpen(true), []);
  const handleCloseAddSheet = useCallback(() => setAddSheetOpen(false), []);
  const handleDeleteCustom = useCallback(
    (modelId: string) => {
      setDeletingModelId(modelId);
      void patchConfig({
        providers: {
          [provider]: {
            additionalModels: additionalModels.filter((model) => model.id !== modelId),
          },
        },
      })
        .catch((error: unknown) => {
          showAlert(
            t("settings.providers.updateErrorTitle"),
            error instanceof Error ? error.message : String(error),
          );
        })
        .finally(() => {
          setDeletingModelId((current) => (current === modelId ? null : current));
        });
    },
    [additionalModels, patchConfig, provider, t],
  );

  const customTrailing = useMemo(
    () => (
      <div className="flex items-center gap-1">
        {additionalModels.length > 0 ? (
          <span className="text-xs text-muted-foreground">{additionalModels.length}</span>
        ) : null}
        <Button
          variant="ghost"
          size="icon-sm"
          type="button"
          onClick={handleOpenAddSheet}
          aria-label={t("settings.providers.models.addModel")}
          data-testid="provider-add-model"
        >
          <Plus className="size-3.5" />
        </Button>
      </div>
    ),
    [additionalModels.length, handleOpenAddSheet, t],
  );

  const discoveredTrailing = useMemo(
    () =>
      refresh ? <DiscoveredTrailing count={discoveredModels.length} refresh={refresh} /> : null,
    [discoveredModels.length, refresh],
  );

  let discoveredBody: ReactNode;
  if (discoveredModels.length === 0) {
    discoveredBody = (
      <MutedRow>
        {loading
          ? t("settings.providers.models.loading")
          : t("settings.providers.models.noneDetected")}
      </MutedRow>
    );
  } else if (filteredDiscovered.length === 0) {
    discoveredBody = <MutedRow>{t("settings.providers.models.noSearchMatches")}</MutedRow>;
  } else {
    discoveredBody = filteredDiscovered.map((model, index) =>
      curating ? (
        <ShownModelRow
          key={model.id}
          model={model}
          first={index === 0}
          checked={shownEditor.shownModels.includes(model.id)}
          onToggle={shownEditor.toggle}
        />
      ) : (
        <DiscoveredModelRow key={model.id} model={model} first={index === 0} />
      ),
    );
  }

  let customBody: ReactNode;
  if (additionalModels.length === 0) {
    customBody = <MutedRow>{t("settings.providers.models.noCustom")}</MutedRow>;
  } else if (filteredCustom.length === 0) {
    customBody = <MutedRow>{t("settings.providers.models.noSearchMatches")}</MutedRow>;
  } else {
    customBody = filteredCustom.map((model, index) => (
      <CustomModelRow
        key={model.id}
        model={model}
        first={index === 0}
        deleting={deletingModelId === model.id}
        onDelete={handleDeleteCustom}
      />
    ));
  }

  return (
    <div className="flex flex-col gap-5" data-testid="provider-models">
      {discovered ? (
        <SettingsSection
          title={t("settings.providers.models.title")}
          trailing={discoveredTrailing}
          info={curating ? t("settings.providers.models.shownInfo") : undefined}
        >
          <ModelAvailability
            entry={entry}
            models={discoveredModels}
            shown={shownEditor.shownModels}
            curating={curating}
          />
          <SearchField
            value={query}
            onChangeText={setQuery}
            placeholder={t("settings.providers.models.searchPlaceholder")}
            clearAccessibilityLabel={t("sessions.actions.clearSearch")}
            fullWidth
            testID="provider-settings-search"
          />
          <SettingsCard>
            {curating && discoveredModels.length > 0 ? (
              <ShownModelsBar
                count={countShownModels(discoveredModels, shownEditor.shownModels)}
                onReset={shownEditor.reset}
              />
            ) : null}
            <div
              className={cn("max-h-80 overflow-y-auto", curating && "border-t border-border/60")}
              data-testid="provider-discovered-models"
            >
              {discoveredBody}
            </div>
          </SettingsCard>
        </SettingsSection>
      ) : null}
      <SettingsSection title={t("settings.providers.models.custom")} trailing={customTrailing}>
        <SettingsCard>{customBody}</SettingsCard>
      </SettingsSection>
      <AddCustomModelSheet
        serverId={serverId}
        provider={provider}
        additionalModels={additionalModels}
        visible={addSheetOpen}
        onClose={handleCloseAddSheet}
      />
    </div>
  );
}

function ModelAvailability({
  entry,
  models,
  shown,
  curating,
}: {
  entry: ProviderEntry;
  models: AgentModelDefinition[];
  shown: readonly string[];
  curating: boolean;
}) {
  const { t } = useTranslation();
  const partial = entry.status === "error" && models.length > 0;
  const unavailable = curating ? unavailableShownModels(models, shown) : [];
  return (
    <>
      {" "}
      {entry.modelsStale || partial ? (
        <div role="status" className="text-xs text-muted-foreground">
          {entry.modelsStale
            ? t("settings.providers.list.stale")
            : t("settings.providers.list.partial")}
          {entry.modelsStale && entry.fetchedAt ? (
            <div>
              {t("settings.providers.list.lastGood", {
                time: new Date(entry.fetchedAt).toLocaleString(),
              })}
            </div>
          ) : null}
        </div>
      ) : null}
      {unavailable.length > 0 ? (
        <div role="status" className="break-all text-xs text-muted-foreground">
          {t("settings.providers.list.unavailableModels", { models: unavailable.join(", ") })}
        </div>
      ) : null}
    </>
  );
}
function DiscoveredTrailing({ count, refresh }: { count: number; refresh: ProviderRefresh }) {
  const checked = useCheckedLabel(refresh);
  const facts = [count > 0 ? String(count) : null, checked].filter(Boolean).join(" · ");
  return (
    <div className="flex items-center gap-1">
      {facts ? <span className="truncate text-xs text-muted-foreground">{facts}</span> : null}
      <ProviderRefreshButton refresh={refresh} form="icon" />
    </div>
  );
}

function MutedRow({ children }: { children: string }) {
  return (
    <div className="flex items-center px-4 py-2 text-xs text-muted-foreground">{children}</div>
  );
}

function DiscoveredModelRow({ model, first }: { model: AgentModelDefinition; first: boolean }) {
  return (
    <div className={cn("flex items-center gap-3 px-4 py-2", !first && "border-t border-border/60")}>
      <ModelRowText model={model} />
    </div>
  );
}

function ShownModelsBar({ count, onReset }: { count: number; onReset: () => void }) {
  const { t } = useTranslation();
  return (
    <SettingsRow
      label={
        count > 0
          ? t("settings.providers.models.shownCount", { count })
          : t("settings.providers.models.allShown")
      }
      testID="provider-shown-models-bar"
    >
      <Button
        variant="secondary"
        size="sm"
        type="button"
        onClick={onReset}
        disabled={count === 0}
        aria-label={t("settings.providers.models.resetShownLabel")}
        data-testid="provider-shown-models-reset"
      >
        {t("settings.providers.models.resetShown")}
      </Button>
    </SettingsRow>
  );
}

function ShownModelRow({
  model,
  first,
  checked,
  onToggle,
}: {
  model: AgentModelDefinition;
  first: boolean;
  checked: boolean;
  onToggle: ShownModelsEditor["toggle"];
}) {
  const handleToggle = useCallback(() => onToggle(model.id), [model.id, onToggle]);
  return (
    <label
      className={cn(
        "flex cursor-pointer items-center gap-3 px-4 py-2 transition-colors hover:bg-muted/40",
        !first && "border-t border-border/60",
      )}
      data-testid={`provider-shown-model-${model.id}`}
    >
      <Checkbox checked={checked} onCheckedChange={handleToggle} aria-label={model.label} />
      <ModelRowText model={model} />
    </label>
  );
}

function ModelRowText({ model }: { model: AgentModelDefinition }) {
  return (
    <>
      <span className="shrink-0 truncate text-sm text-foreground">{model.label}</span>
      <span
        className="shrink-0 truncate font-mono text-xs text-muted-foreground select-text"
        data-pmono=""
      >
        {model.id}
      </span>
      {model.description ? (
        <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">
          {model.description}
        </span>
      ) : null}
    </>
  );
}

function CustomModelRow({
  model,
  first,
  deleting,
  onDelete,
}: {
  model: ProviderOverrideModel;
  first: boolean;
  deleting: boolean;
  onDelete: (modelId: string) => void;
}) {
  const { t } = useTranslation();
  const handleDelete = useCallback(() => onDelete(model.id), [model.id, onDelete]);

  return (
    <div className={cn("flex items-center gap-3 px-4 py-2", !first && "border-t border-border/60")}>
      <span className="min-w-0 shrink truncate text-sm text-foreground">{model.label}</span>
      <span
        className="min-w-0 shrink truncate font-mono text-xs text-muted-foreground select-text"
        data-pmono=""
      >
        {model.id}
      </span>
      <div className="flex-1" />
      <Button
        variant="ghost"
        size="icon-sm"
        type="button"
        onClick={handleDelete}
        disabled={deleting}
        aria-label={t("settings.providers.models.removeModel", { id: model.id })}
      >
        <Trash2 className="size-3.5 text-destructive" />
      </Button>
    </div>
  );
}

function AddCustomModelSheet({
  serverId,
  provider,
  additionalModels,
  visible,
  onClose,
}: {
  serverId: string;
  provider: string;
  additionalModels: ProviderOverrideModel[];
  visible: boolean;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const { patchConfig } = useDaemonConfig(serverId);
  const [input, setInput] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);

  const trimmed = input.trim();
  const canAdd = trimmed.length > 0 && !additionalModels.some((model) => model.id === trimmed);

  useEffect(() => {
    if (!visible) {
      setInput("");
      setError(null);
    }
  }, [visible]);

  const handleAdd = useCallback(() => {
    if (!canAdd) return;
    setError(null);
    setSaving(true);
    void patchConfig({
      providers: {
        [provider]: {
          additionalModels: [...additionalModels, { id: trimmed, label: trimmed }],
        },
      },
    })
      .then(() => onClose())
      .catch((err: unknown) => {
        setError(err instanceof Error ? err.message : t("settings.providers.models.failedToSave"));
      })
      .finally(() => setSaving(false));
  }, [additionalModels, canAdd, onClose, patchConfig, provider, t, trimmed]);

  const handleChange = useCallback((event: ChangeEvent<HTMLInputElement>) => {
    setInput(event.target.value);
  }, []);

  const handleKeyDown = useCallback(
    (event: KeyboardEvent<HTMLInputElement>) => {
      if (event.key === "Enter" && canAdd) {
        event.preventDefault();
        handleAdd();
      }
    },
    [canAdd, handleAdd],
  );

  const header = useMemo<SheetHeader>(
    () => ({ title: t("settings.providers.models.addCustomTitle") }),
    [t],
  );

  return (
    <AdaptiveModalSheet
      header={header}
      visible={visible}
      onClose={onClose}
      desktopMaxWidth={420}
      testID="add-custom-model-sheet"
    >
      <div className="flex flex-col gap-3">
        <label className="text-sm font-medium text-foreground">
          {t("settings.providers.models.modelId")}
        </label>
        <Input
          value={input}
          onChange={handleChange}
          onKeyDown={handleKeyDown}
          placeholder={t("settings.providers.models.modelIdPlaceholder")}
          autoCapitalize="none"
          autoCorrect="off"
        />
        {error ? <p className="text-xs text-destructive">{error}</p> : null}
        <div className="flex justify-end gap-2">
          <Button variant="secondary" type="button" onClick={onClose} disabled={saving}>
            {t("common.actions.cancel")}
          </Button>
          <Button variant="default" type="button" onClick={handleAdd} disabled={!canAdd || saving}>
            {saving ? <Spinner className="size-3.5" data-icon="inline-start" /> : null}
            {saving ? t("settings.providers.models.adding") : t("settings.providers.models.add")}
          </Button>
        </div>
      </div>
    </AdaptiveModalSheet>
  );
}
