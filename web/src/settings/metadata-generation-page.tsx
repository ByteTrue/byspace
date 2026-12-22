// Port of archive/expo-app:packages/app/src/screens/settings/metadata-generation-page.tsx: the
// metadata generation section; DOM view.
import { useCallback, useEffect, useMemo, useState, type ChangeEvent } from "react";
import { useTranslation } from "react-i18next";
import { ArrowUpRight, ChevronRight } from "lucide-react";
import { Button } from "@/ui/button";
import type { AgentProvider } from "@/protocol/agent-types";
import type { MutableDaemonConfigPatch } from "@/protocol/messages";
import { CombinedModelSelector } from "@/provider-selection/combined-model-selector";
import { Spinner } from "@/ui/spinner";
import { Tabs, TabsList, TabsTrigger } from "@/ui/tabs";
import { Textarea } from "@/ui/textarea";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { useProvidersSnapshot } from "@/hooks/use-providers-snapshot";
import { buildSelectableProviderSelectorProviders } from "@/provider-selection/provider-selection";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { showAlert } from "@/platform/alert";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/ui/item";
import { cn } from "cn";

const METADATA_GENERATION_DOCS_URL =
  "https://github.com/ByteTrue/byspace/blob/main/public-docs/metadata-generation.md";
type SelectionMode = "automatic" | "preferred";

const CARD_ROW_CLASS = "rounded-none border-0 border-b border-border px-4 py-3 last:border-b-0";

interface MetadataInstructionsSheetProps {
  initialInstructions: string;
  patchConfig: (patch: MutableDaemonConfigPatch) => Promise<unknown>;
  onClose: () => void;
}

function MetadataInstructionsSheet({
  initialInstructions,
  patchConfig,
  onClose,
}: MetadataInstructionsSheetProps) {
  const { t } = useTranslation();
  const [draft, setDraft] = useState(initialInstructions);
  const [isSaving, setIsSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const header = useMemo<SheetHeader>(
    () => ({
      title: t("settings.metadataGeneration.instructions"),
      subtitle: (
        <span className="text-sm text-muted-foreground">
          {t("settings.metadataGeneration.instructionsHint")}
        </span>
      ),
    }),
    [t],
  );

  const normalizedDraft = draft.trim();
  const canSave = normalizedDraft !== initialInstructions && !isSaving;

  const handleChange = useCallback((event: ChangeEvent<HTMLTextAreaElement>) => {
    setDraft(event.target.value);
    setError(null);
  }, []);

  const handleClose = useCallback(() => {
    if (isSaving) return;
    onClose();
  }, [isSaving, onClose]);

  const handleSave = useCallback(() => {
    if (!canSave) return;
    setIsSaving(true);
    setError(null);
    void (async () => {
      try {
        await patchConfig({ metadataGeneration: { instructions: normalizedDraft } });
        setIsSaving(false);
        onClose();
      } catch (saveError) {
        setError(saveError instanceof Error ? saveError.message : String(saveError));
        setIsSaving(false);
      }
    })();
  }, [canSave, normalizedDraft, onClose, patchConfig]);

  return (
    <AdaptiveModalSheet
      header={header}
      visible
      onClose={handleClose}
      testID="metadata-generation-instructions-sheet"
      desktopMaxWidth={560}
    >
      <Textarea
        value={draft}
        onChange={handleChange}
        placeholder={t("settings.metadataGeneration.instructionsPlaceholder")}
        aria-label={t("settings.metadataGeneration.instructions")}
        className="min-h-[112px]"
        autoFocus
        disabled={isSaving}
        data-testid="metadata-generation-instructions-input"
      />
      {error ? (
        <span
          role="alert"
          className="text-sm text-destructive"
          data-testid="metadata-generation-instructions-error"
        >
          {error}
        </span>
      ) : null}
      <div className="flex justify-end gap-2">
        <Button variant="ghost" onClick={handleClose} disabled={isSaving}>
          {t("common.actions.cancel")}
        </Button>
        <Button
          variant="default"
          onClick={handleSave}
          disabled={!canSave}
          data-testid="metadata-generation-instructions-save"
        >
          {isSaving ? <Spinner data-icon="inline-start" /> : null}
          {t("common.actions.save")}
        </Button>
      </div>
    </AdaptiveModalSheet>
  );
}

function MetadataInstructionsRow({
  savedInstructions,
  patchConfig,
}: {
  savedInstructions: string;
  patchConfig: (patch: MutableDaemonConfigPatch) => Promise<unknown>;
}) {
  const { t } = useTranslation();
  const [isEditing, setIsEditing] = useState(false);
  const label = t("settings.metadataGeneration.instructions");
  const summary = savedInstructions ? savedInstructions.replace(/\s+/g, " ") : undefined;
  const handleOpen = useCallback(() => setIsEditing(true), []);
  const handleClose = useCallback(() => setIsEditing(false), []);

  return (
    <>
      <Item asChild variant="default" className={cn(CARD_ROW_CLASS, "w-full text-left")}>
        <Button
          type="button"
          variant="ghost"
          className="h-auto w-full justify-start gap-2.5 px-4 py-3 font-normal whitespace-normal hover:bg-muted/50"
          onClick={handleOpen}
          aria-label={summary ? `${label}, ${summary}` : label}
          data-testid="metadata-generation-instructions-row"
        >
          <ItemContent>
            <ItemTitle>{label}</ItemTitle>
            <ItemDescription>{t("settings.metadataGeneration.instructionsHint")}</ItemDescription>
          </ItemContent>
          {summary ? (
            <span className="max-w-[40%] truncate text-sm text-muted-foreground">{summary}</span>
          ) : null}
          <ChevronRight className="size-4 shrink-0 text-muted-foreground" />
        </Button>
      </Item>
      {isEditing ? (
        <MetadataInstructionsSheet
          initialInstructions={savedInstructions}
          patchConfig={patchConfig}
          onClose={handleClose}
        />
      ) : null}
    </>
  );
}

export function MetadataGenerationPage({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const { config, isLoading: isConfigLoading, patchConfig } = useDaemonConfig(serverId);
  const snapshot = useProvidersSnapshot(serverId);
  const providers = useMemo(
    () => buildSelectableProviderSelectorProviders(snapshot.entries),
    [snapshot.entries],
  );
  const configuredProviders = config?.metadataGeneration.providers;
  const configuredProvider = configuredProviders?.[0] ?? null;
  const savedMode: SelectionMode = configuredProvider ? "preferred" : "automatic";
  const [draftMode, setDraftMode] = useState<SelectionMode | null>(null);
  const [isSaving, setIsSaving] = useState(false);
  const mode = draftMode ?? savedMode;

  useEffect(() => {
    setDraftMode(null);
  }, [configuredProvider?.model, configuredProvider?.provider]);

  const modeOptions = useMemo(
    () => [
      { value: "automatic" as const, label: t("settings.metadataGeneration.automatic") },
      { value: "preferred" as const, label: t("settings.metadataGeneration.preferred") },
    ],
    [t],
  );

  const saveProviders = useCallback(
    async (providersPatch: { provider: string; model?: string }[]) => {
      setIsSaving(true);
      try {
        await patchConfig({ metadataGeneration: { providers: providersPatch } });
      } catch (error) {
        setDraftMode(null);
        showAlert(
          t("settings.metadataGeneration.saveError"),
          error instanceof Error ? error.message : String(error),
        );
      } finally {
        setIsSaving(false);
      }
    },
    [patchConfig, t],
  );

  const handleModeChange = useCallback(
    (value: string) => {
      const next = modeOptions.find((option) => option.value === value)?.value;
      if (!next) return;
      setDraftMode(next);
      if (next === "automatic") {
        void saveProviders([]);
      }
    },
    [modeOptions, saveProviders],
  );

  const handleModelSelect = useCallback(
    (provider: AgentProvider, model: string) => {
      setDraftMode("preferred");
      void saveProviders([
        { provider, ...(model ? { model } : {}) },
        ...(configuredProviders?.slice(1) ?? []),
      ]);
    },
    [configuredProviders, saveProviders],
  );

  const handleSelectorOpen = useCallback(() => {
    snapshot.refetchIfStale(configuredProvider?.provider);
  }, [configuredProvider?.provider, snapshot]);
  const handleRetryProvider = useCallback(
    (provider: AgentProvider) => snapshot.refresh([provider]),
    [snapshot],
  );
  const docsLink = useMemo(
    () => (
      <Button variant="link" size="sm" asChild>
        <a href={METADATA_GENERATION_DOCS_URL} target="_blank" rel="noreferrer">
          {t("settings.metadataGeneration.docs")}
          <ArrowUpRight data-icon="inline-end" />
        </a>
      </Button>
    ),
    [t],
  );

  if (isConfigLoading || !config) {
    return (
      <div className="flex min-h-[180px] items-center justify-center text-muted-foreground">
        <Spinner className="size-8" />
      </div>
    );
  }

  return (
    <SettingsSection
      title={t("settings.metadataGeneration.title")}
      info={t("settings.metadataGeneration.description")}
      trailing={docsLink}
      testID="metadata-generation-settings"
    >
      <ItemGroup className="gap-0 overflow-hidden rounded-lg border border-border">
        <Item
          variant="default"
          className={CARD_ROW_CLASS}
          data-testid="metadata-generation-model-selection-row"
        >
          <ItemContent>
            <ItemTitle>{t("settings.metadataGeneration.selection")}</ItemTitle>
            <ItemDescription>
              {mode === "automatic"
                ? t("settings.metadataGeneration.automaticHint")
                : t("settings.metadataGeneration.preferredHint")}
            </ItemDescription>
          </ItemContent>
          <Tabs
            value={mode}
            onValueChange={handleModeChange}
            data-testid="metadata-generation-mode"
          >
            <TabsList>
              {modeOptions.map((option) => (
                <TabsTrigger key={option.value} value={option.value}>
                  {option.label}
                </TabsTrigger>
              ))}
            </TabsList>
          </Tabs>
        </Item>
        {mode === "preferred" ? (
          <Item
            variant="default"
            className={CARD_ROW_CLASS}
            data-testid="metadata-generation-model-row"
          >
            <ItemContent>
              <ItemTitle>{t("settings.metadataGeneration.model")}</ItemTitle>
              <ItemDescription>{t("settings.metadataGeneration.modelHint")}</ItemDescription>
            </ItemContent>
            <CombinedModelSelector
              providers={providers}
              selectedProvider={configuredProvider?.provider ?? ""}
              selectedModel={configuredProvider?.model ?? ""}
              onSelect={handleModelSelect}
              isLoading={snapshot.isLoading || snapshot.isFetching}
              onOpen={handleSelectorOpen}
              onRetryProvider={handleRetryProvider}
              isRetryingProvider={snapshot.isRefreshing}
              disabled={isSaving}
              serverId={serverId}
              desktopPlacement="bottom-start"
              desktopMinWidth={360}
            />
          </Item>
        ) : null}
        <MetadataInstructionsRow
          key={serverId}
          savedInstructions={config.metadataGeneration.instructions ?? ""}
          patchConfig={patchConfig}
        />
      </ItemGroup>
    </SettingsSection>
  );
}
