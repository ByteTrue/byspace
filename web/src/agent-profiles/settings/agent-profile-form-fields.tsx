import { useCallback, useMemo, type ChangeEvent, type ReactElement, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { AgentFeature, AgentProvider } from "@/protocol/agent-types";
import { AGENT_PROFILE_TIERS } from "@/protocol/messages";
import { CombinedModelSelector } from "@/provider-selection/combined-model-selector";
import { SettingsCard, SettingsCollapsibleRow } from "@/components/settings";
import { Field, FieldDescription, FieldLabel } from "@/ui/field";
import { Input } from "@/ui/input";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/ui/item";
import { Switch } from "@/ui/switch";
import { Tabs, TabsList, TabsTrigger } from "@/ui/tabs";
import { Textarea } from "@/ui/textarea";
import { Button } from "@/ui/button";
import {
  SELECT_FIELD_BUTTON_CLASS,
  SelectField,
  SelectFieldTrigger,
  type SelectFieldDisplay,
  type SelectFieldOption,
} from "@/widgets/select-field";
import { useProvidersSnapshot } from "@/hooks/use-providers-snapshot";
import { buildSelectableProviderSelectorProviders } from "@/provider-selection/provider-selection";
import { ICON_SIZE } from "@/styles/theme";
import { AgentProfileGlyph } from "@/agent-profiles/internal/agent-profile-glyph";
import type {
  AgentProfileFormModel,
  AgentProfileFormOption,
  AgentProfileFormState,
} from "@/agent-profiles/internal/profile-form-model";
import { AgentProfileIconButton } from "./agent-profile-appearance-field";

const UNSET_VALUE = "";

function toSelectOptions(options: AgentProfileFormOption[]): SelectFieldOption<string>[] {
  return options.map((option) => ({
    id: option.id,
    value: option.value,
    label: option.label,
    ...(option.description ? { description: option.description } : {}),
    testID: option.testID,
  }));
}

function canUseSegmentedThinking(options: readonly AgentProfileFormOption[]): boolean {
  return (
    options.length >= 2 &&
    options.length <= 4 &&
    options.every((option) => option.label.trim().length <= 12)
  );
}

export interface AgentProfileFormFieldsProps {
  serverId: string;
  model: AgentProfileFormModel;
  state: AgentProfileFormState;
  controlSize?: "sm" | "md";
  /** Embeds the icon+color picker beside the Name input (used in sheets; drawer places it in its hero). */
  showInlineIcon?: boolean;
  /** Collapses Mode, Thinking, System Prompt, Notes, and Options behind a SettingsCollapsibleRow until expanded. */
  collapsibleDefaults?: boolean;
}

function ThinkingField({
  state,
  onSelectChange,
  onSegmentChange,
}: {
  state: AgentProfileFormState;
  onSelectChange: (value: string, display: SelectFieldDisplay) => void;
  onSegmentChange: (value: string) => void;
}): ReactElement | null {
  const { t } = useTranslation();
  const thinkingOptions = useMemo(
    () => toSelectOptions(state.thinkingOptions),
    [state.thinkingOptions],
  );
  if (!state.disclosure.showThinkingField) {
    return null;
  }
  if (canUseSegmentedThinking(state.thinkingOptions)) {
    return (
      <Field data-testid="agent-profile-thinking-field">
        <FieldLabel>{t("settings.host.agentProfiles.thinkingLabel")}</FieldLabel>
        <Tabs
          value={state.thinkingOptionId || ""}
          onValueChange={onSegmentChange}
          data-testid="agent-profile-thinking-trigger"
        >
          <TabsList className="w-full">
            {state.thinkingOptions.map((option) => (
              <TabsTrigger
                key={option.value}
                value={option.value}
                disabled={state.isSubmitting}
                data-testid={option.testID}
              >
                {option.label}
              </TabsTrigger>
            ))}
          </TabsList>
        </Tabs>
      </Field>
    );
  }
  return (
    <SelectField
      label={t("settings.host.agentProfiles.thinkingLabel")}
      value={state.thinkingOptionId || UNSET_VALUE}
      selectedDisplay={state.thinkingDisplay}
      options={thinkingOptions}
      onChange={onSelectChange}
      placeholder={t("settings.host.agentProfiles.thinkingLabel")}
      emptyText={t("settings.host.agentProfiles.noThinkingOptions")}
      disabled={state.isSubmitting}
      searchable={thinkingOptions.length > 6}
      title={t("settings.host.agentProfiles.thinkingLabel")}
      testID="agent-profile-thinking-field"
      triggerTestID="agent-profile-thinking-trigger"
    />
  );
}

function AgentProfileFeatureRow({
  feature,
  disabled,
  model,
}: {
  feature: AgentFeature;
  disabled: boolean;
  model: AgentProfileFormModel;
}): ReactElement {
  const handleToggle = useCallback(
    (value: boolean) => model.setFeatureValue(feature.id, value),
    [feature.id, model],
  );
  const handleSelect = useCallback(
    (value: string) => model.setFeatureValue(feature.id, value),
    [feature.id, model],
  );
  const selectOptions = useMemo<SelectFieldOption<string>[]>(
    () =>
      feature.type === "select"
        ? feature.options.map((option) => ({
            id: option.id,
            value: option.id,
            label: option.label,
            ...(option.description ? { description: option.description } : {}),
            testID: `agent-profile-feature-option-${feature.id}-${option.id}`,
          }))
        : [],
    [feature],
  );
  const selectedDisplay = useMemo<SelectFieldDisplay | null>(() => {
    if (feature.type !== "select" || !feature.value) {
      return null;
    }
    const option = feature.options.find((candidate) => candidate.id === feature.value);
    return { label: option?.label ?? feature.value };
  }, [feature]);

  if (feature.type === "select") {
    return (
      <Item variant="outline" size="sm" data-testid={`agent-profile-feature-row-${feature.id}`}>
        <SelectField
          label={feature.label}
          value={feature.value}
          selectedDisplay={selectedDisplay}
          options={selectOptions}
          onChange={handleSelect}
          placeholder={feature.label}
          emptyText={feature.label}
          disabled={disabled}
          {...(feature.description ? { hint: feature.description } : {})}
          title={feature.label}
          testID={`agent-profile-feature-field-${feature.id}`}
          triggerTestID={`agent-profile-feature-trigger-${feature.id}`}
        />
      </Item>
    );
  }

  return (
    <Item variant="outline" size="sm" data-testid={`agent-profile-feature-row-${feature.id}`}>
      <ItemContent className="min-w-0">
        <ItemTitle>{feature.label}</ItemTitle>
        {feature.description ? <ItemDescription>{feature.description}</ItemDescription> : null}
      </ItemContent>
      <Switch
        checked={feature.value === true}
        onCheckedChange={handleToggle}
        disabled={disabled}
        aria-label={feature.label}
        data-testid={`agent-profile-feature-switch-${feature.id}`}
      />
    </Item>
  );
}

function AgentProfileAdvancedFields({
  model,
  state,
  onModeChange,
  onThinkingSelectChange,
  onThinkingSegmentChange,
  onTierChange,
}: {
  model: AgentProfileFormModel;
  state: AgentProfileFormState;
  onModeChange: (value: string, display: SelectFieldDisplay) => void;
  onThinkingSelectChange: (value: string, display: SelectFieldDisplay) => void;
  onThinkingSegmentChange: (value: string) => void;
  onTierChange: (value: string) => void;
}): ReactElement {
  const { t } = useTranslation();
  const modeOptions = useMemo(() => toSelectOptions(state.modeOptions), [state.modeOptions]);
  const providerOptionsTitle = state.providerDisplay?.label
    ? t("settings.host.agentProfiles.providerOptionsLabel", {
        provider: state.providerDisplay.label,
      })
    : t("settings.host.agentProfiles.featuresLabel");

  const handleSystemPromptInput = useCallback(
    (event: ChangeEvent<HTMLTextAreaElement>) => model.setSystemPrompt(event.target.value),
    [model],
  );
  const handleNotesInput = useCallback(
    (event: ChangeEvent<HTMLTextAreaElement>) => model.setNotes(event.target.value),
    [model],
  );

  return (
    <>
      {state.disclosure.showModeField ? (
        <SelectField
          label={t("settings.host.agentProfiles.modeLabel")}
          value={state.modeId || UNSET_VALUE}
          selectedDisplay={state.modeDisplay}
          options={modeOptions}
          onChange={onModeChange}
          placeholder={t("settings.host.agentProfiles.modeLabel")}
          emptyText={t("settings.host.agentProfiles.noModes")}
          disabled={state.isSubmitting}
          searchable={modeOptions.length > 6}
          title={t("settings.host.agentProfiles.modeLabel")}
          testID="agent-profile-mode-field"
          triggerTestID="agent-profile-mode-trigger"
        />
      ) : null}

      <ThinkingField
        state={state}
        onSelectChange={onThinkingSelectChange}
        onSegmentChange={onThinkingSegmentChange}
      />

      <Field data-testid="agent-profile-tier-field">
        <FieldLabel>{t("settings.host.agentProfiles.tierLabel")}</FieldLabel>
        <Tabs
          value={state.tier}
          onValueChange={onTierChange}
          data-testid="agent-profile-tier-control"
        >
          <TabsList className="w-full">
            {AGENT_PROFILE_TIERS.map((tier) => (
              <TabsTrigger
                key={tier}
                value={tier}
                disabled={state.isSubmitting}
                data-testid={`agent-profile-tier-${tier}`}
              >
                {t(`settings.host.agentProfiles.tiers.${tier}`)}
              </TabsTrigger>
            ))}
          </TabsList>
        </Tabs>
        <FieldDescription data-testid="agent-profile-tier-field-hint">
          {t("settings.host.agentProfiles.tierHint")}
        </FieldDescription>
      </Field>

      <Field data-testid="agent-profile-system-prompt-field">
        <FieldLabel>{t("settings.host.agentProfiles.systemPromptLabel")}</FieldLabel>
        <Textarea
          value={state.systemPrompt}
          onChange={handleSystemPromptInput}
          placeholder={t("settings.host.agentProfiles.systemPromptPlaceholder")}
          rows={3}
          disabled={state.isSubmitting}
          aria-label={t("settings.host.agentProfiles.systemPromptLabel")}
          data-testid="agent-profile-system-prompt-input"
        />
        <FieldDescription data-testid="agent-profile-system-prompt-field-hint">
          {t("settings.host.agentProfiles.systemPromptHint")}
        </FieldDescription>
      </Field>

      <Field data-testid="agent-profile-notes-field">
        <FieldLabel>{t("settings.host.agentProfiles.notesLabel")}</FieldLabel>
        <Textarea
          value={state.notes}
          onChange={handleNotesInput}
          placeholder={t("settings.host.agentProfiles.notesPlaceholder")}
          rows={3}
          disabled={state.isSubmitting}
          aria-label={t("settings.host.agentProfiles.notesLabel")}
          data-testid="agent-profile-notes-input"
        />
        <FieldDescription data-testid="agent-profile-notes-field-hint">
          {t("settings.host.agentProfiles.notesHint")}
        </FieldDescription>
      </Field>

      {state.disclosure.showFeaturesField ? (
        <Field data-testid="agent-profile-features-field">
          <FieldLabel>{providerOptionsTitle}</FieldLabel>
          <ItemGroup data-testid="agent-profile-features-card">
            {state.features.map((feature) => (
              <AgentProfileFeatureRow
                key={feature.id}
                feature={feature}
                disabled={state.isSubmitting}
                model={model}
              />
            ))}
          </ItemGroup>
        </Field>
      ) : null}
    </>
  );
}

/**
 * Shared profile form body used by both the desktop inspector drawer and the modal sheet.
 */
export function AgentProfileFormFields({
  serverId,
  model,
  state,
  controlSize = "md",
  showInlineIcon = true,
  collapsibleDefaults = false,
}: AgentProfileFormFieldsProps): ReactElement {
  const { t } = useTranslation();
  const { entries, isLoading, isFetching, isRefreshing, refresh } = useProvidersSnapshot(serverId, {
    cwd: null,
  });

  const modelSelectorProviders = useMemo(
    () =>
      buildSelectableProviderSelectorProviders(entries, {
        selectedProvider: state.provider || null,
      }),
    [entries, state.provider],
  );

  const modelTriggerLeading = useMemo(
    () =>
      state.provider ? (
        <AgentProfileGlyph provider={state.provider} serverId={serverId} size={ICON_SIZE.sm} />
      ) : null,
    [serverId, state.provider],
  );

  const renderModelTrigger = useCallback(
    ({
      selectedModelLabel,
      onPress,
      disabled,
      isOpen,
    }: {
      selectedModelLabel: string;
      onPress: () => void;
      disabled: boolean;
      isOpen: boolean;
    }): ReactNode => {
      const displayLabel =
        state.modelDisplay?.label ?? state.providerDisplay?.label ?? selectedModelLabel;
      return (
        <Button
          type="button"
          variant="outline"
          onClick={onPress}
          disabled={disabled}
          aria-expanded={isOpen}
          data-testid="agent-profile-model-trigger"
          className={SELECT_FIELD_BUTTON_CLASS}
        >
          <SelectFieldTrigger
            label={displayLabel}
            isPlaceholder={!state.provider}
            placeholder={t("settings.host.agentProfiles.chooseModelPlaceholder")}
            leading={modelTriggerLeading}
          />
        </Button>
      );
    },
    [
      modelTriggerLeading,
      state.modelDisplay?.label,
      state.provider,
      state.providerDisplay?.label,
      t,
    ],
  );

  const handleAppearanceChange = useCallback(
    (value: { icon: string; color: string }) => model.setAppearance(value),
    [model],
  );

  const handleNameInput = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => model.setName(event.target.value),
    [model],
  );

  const handleModelSelect = useCallback(
    (provider: AgentProvider, modelId: string) => {
      const entry = entries?.find((candidate) => candidate.provider === provider);
      const modelDef = entry?.models?.find((candidate) => candidate.id === modelId);
      model.setProviderModel(provider, modelId, {
        provider: { label: entry?.label ?? provider },
        model: modelId ? { label: modelDef?.label ?? modelId } : null,
      });
    },
    [entries, model],
  );

  const handleRetryProvider = useCallback(
    (provider: AgentProvider) => {
      void refresh([provider]);
    },
    [refresh],
  );

  const handleModeChange = useCallback(
    (value: string, display: SelectFieldDisplay) => model.setMode(value, value ? display : null),
    [model],
  );

  const handleThinkingSelectChange = useCallback(
    (value: string, display: SelectFieldDisplay) =>
      model.setThinking(value, value ? display : null),
    [model],
  );

  const handleThinkingSegmentChange = useCallback(
    (value: string) => {
      const option = state.thinkingOptions.find((candidate) => candidate.value === value);
      model.setThinking(value, option ? { label: option.label } : null);
    },
    [model, state.thinkingOptions],
  );

  const handleTierChange = useCallback(
    (value: string) => {
      const next = AGENT_PROFILE_TIERS.find((tier) => tier === value);
      if (next) {
        model.setTier(next);
      }
    },
    [model],
  );

  const hasRuntimeDefaults =
    state.disclosure.showModeField ||
    state.disclosure.showThinkingField ||
    state.disclosure.showFeaturesField;

  const defaultsSummary = useMemo(() => {
    const parts: string[] = [];
    if (state.modeDisplay?.label) {
      parts.push(state.modeDisplay.label);
    }
    if (state.thinkingDisplay?.label) {
      parts.push(state.thinkingDisplay.label);
    }
    if (state.features.length > 0) {
      parts.push(
        state.features.length === 1
          ? t("settings.host.agentProfiles.featureCountOne", { count: state.features.length })
          : t("settings.host.agentProfiles.featureCount", { count: state.features.length }),
      );
    }
    if (state.systemPrompt.trim()) {
      parts.push(t("settings.host.agentProfiles.systemPromptLabel"));
    }
    if (!state.notes.trim() && !state.systemPrompt.trim() && hasRuntimeDefaults) {
      parts.push(t("settings.host.agentProfiles.addRoutingNoteShort"));
    }
    return parts.join(" · ");
  }, [
    hasRuntimeDefaults,
    state.features.length,
    state.modeDisplay?.label,
    state.notes,
    state.systemPrompt,
    state.thinkingDisplay?.label,
    t,
  ]);

  const collapsibleLabel = t("settings.host.agentProfiles.customizeSettings");

  const advancedFields = (
    <AgentProfileAdvancedFields
      model={model}
      state={state}
      onModeChange={handleModeChange}
      onThinkingSelectChange={handleThinkingSelectChange}
      onThinkingSegmentChange={handleThinkingSegmentChange}
      onTierChange={handleTierChange}
    />
  );

  return (
    <div className="flex flex-col gap-4">
      <Field data-testid="agent-profile-model-field">
        <FieldLabel>{t("settings.host.agentProfiles.modelLabel")}</FieldLabel>
        <CombinedModelSelector
          providers={modelSelectorProviders}
          selectedProvider={state.provider}
          selectedModel={state.modelId}
          onSelect={handleModelSelect}
          isLoading={isLoading || isFetching}
          renderTrigger={renderModelTrigger}
          triggerFill
          serverId={serverId}
          disabled={state.isSubmitting}
          onRetryProvider={handleRetryProvider}
          isRetryingProvider={isRefreshing}
        />
      </Field>

      <Field data-testid="agent-profile-name-field">
        <FieldLabel>{t("settings.host.agentProfiles.nameLabel")}</FieldLabel>
        <div className="flex flex-row items-center gap-2">
          {showInlineIcon ? (
            <AgentProfileIconButton
              label={t("settings.host.agentProfiles.iconLabel")}
              icon={state.icon}
              color={state.color}
              provider={state.provider || undefined}
              serverId={serverId}
              onChange={handleAppearanceChange}
              disabled={state.isSubmitting}
              size={controlSize}
              triggerTestID="agent-profile-icon-trigger"
            />
          ) : null}
          <div className="min-w-0 flex-1">
            <Input
              value={state.name}
              onChange={handleNameInput}
              placeholder={t("settings.host.agentProfiles.namePlaceholder")}
              autoCapitalize="none"
              autoCorrect="off"
              disabled={state.isSubmitting}
              aria-label={t("settings.host.agentProfiles.nameLabel")}
              data-testid="agent-profile-name-input"
            />
          </div>
        </div>
      </Field>

      {collapsibleDefaults ? (
        <SettingsCard>
          <SettingsCollapsibleRow
            label={collapsibleLabel}
            summary={defaultsSummary || undefined}
            testID="agent-profile-customize"
          >
            <div className="flex flex-col gap-4 p-4">{advancedFields}</div>
          </SettingsCollapsibleRow>
        </SettingsCard>
      ) : (
        advancedFields
      )}

      {state.submitError ? (
        <span
          role="alert"
          className="text-sm text-destructive"
          data-testid="agent-profile-submit-error"
        >
          {state.submitError}
        </span>
      ) : null}
    </div>
  );
}
