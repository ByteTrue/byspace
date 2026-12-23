import { useCallback, useEffect, useMemo, useState, useSyncExternalStore } from "react";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import type { AgentProvider, AgentSessionConfig } from "@/protocol/agent-types";
import { useHostRuntimeConnection, useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { mergeProviderPreferences, useFormPreferences } from "../hooks/use-form-preferences";
import { openDraftFeatures } from "./draft/draft-features-model";

type DraftFeatureConfig = Pick<
  AgentSessionConfig,
  "provider" | "cwd" | "modeId" | "model" | "thinkingOptionId"
>;

const NO_VALUES: Record<string, unknown> = {};

export class ProviderFeatureError extends Error {
  constructor(
    readonly provider: AgentProvider | null,
    readonly reason: "host-disconnected" | "daemon-error",
    message: string,
    cause?: unknown,
  ) {
    super(message, { cause });
    this.name = "ProviderFeatureError";
  }
}

export function useDraftAgentFeatures(input: {
  serverId: string | null | undefined;
  provider: AgentProvider | null;
  cwd: string | null | undefined;
  modeId: string | null | undefined;
  modelId: string | null | undefined;
  thinkingOptionId: string | null | undefined;
  initialFeatureValues?: Record<string, unknown>;
  initialThinkingOptionId?: string | null;
}) {
  const { t } = useTranslation();
  const { serverId, provider, cwd, modeId, modelId, thinkingOptionId } = input;
  const [model] = useState(() =>
    openDraftFeatures({
      provider,
      seed: input.initialFeatureValues,
      initialThinkingOptionId: input.initialThinkingOptionId,
    }),
  );
  const state = useSyncExternalStore(model.subscribe, model.getState, model.getState);
  const connection = useHostRuntimeConnection(serverId ?? "");
  const isConnected = useHostRuntimeIsConnected(serverId ?? "");
  const { preferences, updatePreferences } = useFormPreferences();
  const normalizedCwd = cwd?.trim() || "";
  const remembered = preferences.providerPreferences?.[provider ?? ""]?.featureValues ?? NO_VALUES;

  useEffect(() => model.observeProvider(provider), [model, provider]);
  useEffect(() => model.setRemembered(provider, remembered), [model, provider, remembered]);

  const draftConfig = useMemo<DraftFeatureConfig | null>(() => {
    // A manual choice reaches the form before the options model observes it.
    if (!provider || !normalizedCwd || provider !== state.provider) return null;
    return {
      provider,
      cwd: normalizedCwd,
      ...(modeId ? { modeId } : {}),
      ...(modelId ? { model: modelId } : {}),
      ...(thinkingOptionId ? { thinkingOptionId } : {}),
    };
  }, [modeId, modelId, normalizedCwd, provider, state.provider, thinkingOptionId]);
  const requestKey = JSON.stringify([serverId ?? null, draftConfig]);
  useEffect(() => model.requestFeatures(requestKey), [model, requestKey]);

  const featuresQuery = useQuery({
    queryKey: ["providerFeatures", requestKey],
    enabled: Boolean(serverId && connection && isConnected && draftConfig),
    staleTime: 5 * 60 * 1000,
    queryFn: async () => {
      if (!connection || !draftConfig)
        throw new ProviderFeatureError(
          provider,
          "host-disconnected",
          t("workspace.terminal.hostDisconnected"),
        );
      const payload = await connection.listProviderFeatures(draftConfig);
      if (payload.error) throw new ProviderFeatureError(provider, "daemon-error", payload.error);
      return { requestKey, features: payload.features ?? [] };
    },
  });
  useEffect(() => {
    if (featuresQuery.data)
      model.applyFeatures(featuresQuery.data.requestKey, featuresQuery.data.features);
  }, [featuresQuery.data, model]);

  const setFeatureValue = useCallback(
    (featureId: string, value: unknown) => {
      model.observeProvider(provider);
      model.setFeatureValue(featureId, value);
      if (!provider) return;
      void updatePreferences((current) =>
        mergeProviderPreferences({
          preferences: current,
          provider,
          updates: { featureValues: { [featureId]: value } },
        }),
      ).catch((error) => {
        console.warn("[useDraftAgentFeatures] persist feature preference failed", error);
      });
    },
    [model, provider, updatePreferences],
  );

  const matchesProvider = state.provider === provider;
  const features = matchesProvider ? state.features : [];
  const hasValues = matchesProvider && Object.keys(state.values).length > 0;
  return {
    features,
    featureValues: hasValues ? state.values : undefined,
    isLoading: featuresQuery.isLoading,
    setFeatureValue,
    applyProfileFeatureValues: model.applyProfile,
  };
}
