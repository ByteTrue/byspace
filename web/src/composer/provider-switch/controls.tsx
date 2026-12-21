import { useCallback, useMemo, useEffect } from "react";
import { useTranslation } from "react-i18next";
import type { ProviderSnapshotEntry } from "@/protocol/agent-types";
import { ProviderSwitchSchema, type ProviderSwitch } from "@/protocol/messages";
import { DraftAgentControls, type DraftAgentControlsProps } from "@/composer/agent-controls";
import { buildSelectableProviderSelectorProviders } from "@/provider-selection/provider-selection";
import { resolveProviderDefinition } from "@/utils/provider-definitions";
import { useDraftAgentFeatures } from "@/composer/use-draft-agent-features";
import { Button } from "@/ui/button";
import { useProviderSwitch, useProviderSwitchFailure } from "./store";

const emptyEntries: ProviderSnapshotEntry[] = [];

export function ProviderSwitchControls({
  serverId,
  agentId,
  cwd,
  draft,
  entries = emptyEntries,
  disabled,
  isCompactLayout,
}: {
  serverId: string;
  agentId: string;
  cwd: string;
  draft: ProviderSwitch;
  entries?: ProviderSnapshotEntry[];
  disabled: boolean;
  isCompactLayout?: boolean;
}) {
  const { t } = useTranslation();
  const stage = useProviderSwitch((state) => state.stage);
  const entry = entries.find((item) => item.provider === draft.provider);
  const features = useDraftAgentFeatures({
    serverId,
    provider: draft.provider,
    cwd,
    modeId: draft.modeId,
    modelId: draft.model,
    thinkingOptionId: draft.thinkingOptionId,
    initialFeatureValues: draft.featureValues,
  });
  const failure = useProviderSwitchFailure(serverId, agentId);
  useEffect(() => {
    if (!draft.featureValues && features.featureValues)
      stage(
        serverId,
        agentId,
        ProviderSwitchSchema.parse({ ...draft, featureValues: features.featureValues }),
      );
  }, [draft, features.featureValues, stage, serverId, agentId]);
  const cancel = useCallback(() => stage(serverId, agentId, null), [stage, serverId, agentId]);
  const props = useMemo<DraftAgentControlsProps>(() => {
    const patch = (change: Partial<ProviderSwitch>) =>
      stage(serverId, agentId, { ...draft, ...change });
    const models = entry?.models ?? [];
    const model = models.find((item) => item.id === draft.model);
    const definition = resolveProviderDefinition(draft.provider, entries);
    return {
      providerDefinitions: definition ? [definition] : [],
      selectedProvider: draft.provider,
      modeOptions: entry?.modes ?? [],
      selectedMode: draft.modeId ?? entry?.defaultModeId ?? "",
      onSelectMode: (modeId) => patch({ modeId }),
      models,
      selectedModel: draft.model ?? "",
      onSelectModel: (modelId) => patch({ model: modelId, thinkingOptionId: null }),
      isModelLoading: entry?.status === "loading",
      isAllModelsLoading: false,
      modelSelectorProviders: buildSelectableProviderSelectorProviders(entries),
      onSelectProviderAndModel: (provider, modelId) =>
        stage(serverId, agentId, { provider, model: modelId }),
      thinkingOptions: model?.thinkingOptions ?? [],
      selectedThinkingOptionId: draft.thinkingOptionId ?? model?.defaultThinkingOptionId ?? "",
      onSelectThinkingOption: (thinkingOptionId) => patch({ thinkingOptionId }),
      onApplyAgentProfile: (profile) =>
        stage(
          serverId,
          agentId,
          ProviderSwitchSchema.parse({
            provider: profile.provider,
            model: profile.modelId,
            modeId: profile.modeId,
            thinkingOptionId: profile.thinkingOptionId,
            featureValues: profile.featureValues,
          }),
        ),
      features: features.features,
      onSetFeature: (id, value) => {
        features.setFeatureValue(id, value);
        patch({
          featureValues: ProviderSwitchSchema.parse({
            provider: draft.provider,
            featureValues: { ...draft.featureValues, [id]: value },
          }).featureValues,
        });
      },
      disabled,
      modelSelectorServerId: serverId,
      isCompactLayout,
    };
  }, [stage, serverId, agentId, draft, entry, entries, features, disabled, isCompactLayout]);
  return (
    <div className="flex min-w-0 flex-col gap-1" data-testid="provider-switch-draft">
      <div className="flex items-center gap-2 text-xs text-muted-foreground">
        <span>{t("providerSwitch.staged", { provider: entry?.label ?? draft.provider })}</span>
        <Button variant="ghost" size="sm" onClick={cancel}>
          {t("providerSwitch.cancel")}
        </Button>
      </div>
      {failure && (
        <span className="text-xs text-destructive" role="alert">
          {failure}
        </span>
      )}
      <DraftAgentControls {...props} />
    </div>
  );
}
