import { useCallback, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import type { ProviderSnapshotEntry } from "@/protocol/agent-types";
import { ProviderSwitchSchema, type ProviderSwitch } from "@/protocol/messages";
import { DraftAgentControls, type DraftAgentControlsProps } from "@/composer/agent-controls";
import { buildSelectableProviderSelectorProviders } from "@/provider-selection/provider-selection";
import { resolveProviderDefinition } from "@/utils/provider-definitions";
import { useDraftAgentFeatures } from "@/composer/use-draft-agent-features";
import { Button } from "@/ui/button";
import type { AgentClient } from "@/daemon/daemon-connection";
import { DeliveryUnconfirmedError } from "@/daemon/delivery-error";
import {
  failProviderSwitch,
  settleProviderSwitch,
  captureProviderSwitch,
  useProviderSwitch,
  useProviderSwitchFailure,
} from "./store";

function readReceipt(key: string) {
  try {
    return globalThis.sessionStorage?.getItem(key) ?? null;
  } catch {
    return null;
  }
}

const emptyEntries: ProviderSnapshotEntry[] = [];

export function ProviderSwitchControls({
  serverId,
  agentId,
  cwd,
  draft,
  running,
  client,
  entries = emptyEntries,
  disabled,
  isCompactLayout,
}: {
  serverId: string;
  agentId: string;
  cwd: string;
  draft: ProviderSwitch;
  running?: boolean;
  client?: AgentClient | null;
  entries?: ProviderSnapshotEntry[];
  disabled: boolean;
  isCompactLayout?: boolean;
}) {
  const { t } = useTranslation();
  const stage = useProviderSwitch((state) => state.stage);
  const stageFeatureDefaults = useProviderSwitch((state) => state.stageFeatureDefaults);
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
  const effectiveDraft = useMemo<ProviderSwitch>(() => {
    if (draft.featureValues || !features.featureValues) return draft;
    return ProviderSwitchSchema.parse({ ...draft, featureValues: features.featureValues });
  }, [draft, features.featureValues]);
  useEffect(() => {
    if (!features.featureValues) return;
    stageFeatureDefaults(serverId, agentId, draft.provider, features.featureValues);
  }, [stageFeatureDefaults, serverId, agentId, draft.provider, features.featureValues]);
  const receiptKey = "@byspace:switch-now:" + JSON.stringify([serverId, agentId]);
  const [pending, setPending] = useState<string | null>(() => readReceipt(receiptKey));
  const clear = useCallback(
    (id: string) => {
      if (readReceipt(receiptKey) === id) globalThis.sessionStorage.removeItem(receiptKey);
      setPending((current) => (current === id ? null : current));
    },
    [receiptKey],
  );
  // Check the durable receipt even if the transport still awaits a dropped reply.
  useEffect(() => {
    if (!client || !pending) return;
    let closed = false;
    let misses = 0;
    let timer: ReturnType<typeof setTimeout>;
    const check = async () => {
      const status = await client.getMessageDelivery(agentId, pending).catch(() => null);
      if (closed) return;
      if (status === "accepted") {
        clear(pending);
        settleProviderSwitch(serverId, agentId, draft);
      } else if (status === "unknown" && ++misses >= 4) {
        clear(pending);
        failProviderSwitch(serverId, agentId, new Error(t("composer.attachments.deliveryUnknown")));
      } else {
        timer = setTimeout(check, 1500);
      }
    };
    timer = setTimeout(check, 750);
    return () => {
      closed = true;
      clearTimeout(timer);
    };
  }, [agentId, serverId, client, pending, draft, clear, t]);
  const switchNow = useCallback(async () => {
    if (!client || pending) return;
    const id = crypto.randomUUID();
    try {
      globalThis.sessionStorage?.setItem(receiptKey, id);
      setPending(id);
      await client.switchAgentProvider(agentId, id, effectiveDraft, !!running);
      clear(id);
      settleProviderSwitch(serverId, agentId, draft);
    } catch (error) {
      if (error instanceof DeliveryUnconfirmedError) return;
      clear(id);
      if (captureProviderSwitch(serverId, agentId) === draft)
        failProviderSwitch(serverId, agentId, error);
    }
  }, [agentId, clear, client, draft, effectiveDraft, pending, receiptKey, running, serverId]);
  const cancel = useCallback(() => {
    if (pending) clear(pending);
    stage(serverId, agentId, null);
  }, [stage, serverId, agentId, pending, clear]);
  const props = useMemo<DraftAgentControlsProps>(() => {
    const patch = (change: Partial<ProviderSwitch>) =>
      stage(serverId, agentId, { ...effectiveDraft, ...change });
    const models = entry?.models ?? [];
    const model = models.find((item) => item.id === effectiveDraft.model);
    const definition = resolveProviderDefinition(effectiveDraft.provider, entries);
    return {
      providerDefinitions: definition ? [definition] : [],
      selectedProvider: effectiveDraft.provider,
      modeOptions: entry?.modes ?? [],
      selectedMode: effectiveDraft.modeId ?? entry?.defaultModeId ?? "",
      onSelectMode: (modeId) => patch({ modeId }),
      models,
      selectedModel: effectiveDraft.model ?? "",
      onSelectModel: (modelId) => patch({ model: modelId, thinkingOptionId: null }),
      isModelLoading: entry?.status === "loading",
      isAllModelsLoading: false,
      modelSelectorProviders: buildSelectableProviderSelectorProviders(entries),
      onSelectProviderAndModel: (provider, modelId) =>
        stage(serverId, agentId, { provider, model: modelId }),
      thinkingOptions: model?.thinkingOptions ?? [],
      selectedThinkingOptionId:
        effectiveDraft.thinkingOptionId ?? model?.defaultThinkingOptionId ?? "",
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
            provider: effectiveDraft.provider,
            featureValues: { ...effectiveDraft.featureValues, [id]: value },
          }).featureValues,
        });
      },
      disabled,
      modelSelectorServerId: serverId,
      isCompactLayout,
    };
  }, [
    stage,
    serverId,
    agentId,
    effectiveDraft,
    entry,
    entries,
    features,
    disabled,
    isCompactLayout,
  ]);
  return (
    <div className="flex min-w-0 flex-col gap-1" data-testid="provider-switch-draft">
      <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
        <span>{t("providerSwitch.staged", { provider: entry?.label ?? draft.provider })}</span>
        {client && (
          <Button
            size="sm"
            type="button"
            disabled={disabled || !!pending || !entry || entry.status === "loading"}
            onClick={switchNow}
          >
            {t(running ? "providerSwitch.interrupt" : "providerSwitch.now")}
          </Button>
        )}
        <Button variant="ghost" size="sm" onClick={cancel}>
          {t("providerSwitch.cancel")}
        </Button>
      </div>
      {failure && (
        <span className="text-xs text-destructive" role="alert">
          {failure}
        </span>
      )}
      <DraftAgentControls {...props} disabled={disabled || !!pending} />
    </div>
  );
}
