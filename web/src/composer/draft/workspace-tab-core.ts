import type { CreateAgentInitialValues } from "@/hooks/use-agent-form-state";
import type { ChiefProvider } from "@/protocol/messages";
import { resolveSubmissionReadiness } from "@/provider-selection/provider-selection";
import type { WorkspaceDraftTabSetup } from "@/workspace-tabs/model";

export interface ChiefDraftDefaults {
  provider?: ChiefProvider;
  model?: string | null;
  thinkingOptionId?: string | null;
  modeId?: string | null;
}

function pickDraftField<T>(primary?: T | null, fallback?: T | null): T | undefined {
  if (primary !== undefined && primary !== null) return primary;
  if (fallback !== undefined && fallback !== null) return fallback;
  return undefined;
}

function mergeDraftInitialFields(
  setup: Partial<WorkspaceDraftTabSetup>,
  chief: ChiefDraftDefaults,
): CreateAgentInitialValues {
  return {
    provider: pickDraftField(setup.provider, chief.provider),
    modeId: pickDraftField(setup.modeId, chief.modeId),
    model: pickDraftField(setup.model, chief.model),
    thinkingOptionId: pickDraftField(setup.thinkingOptionId, chief.thinkingOptionId),
    ...(setup.systemPrompt ? { systemPrompt: setup.systemPrompt } : {}),
  };
}

export function buildDraftInitialValues(input: {
  initialSetup: WorkspaceDraftTabSetup | null;
  chiefDefaults?: ChiefDraftDefaults | null;
}): CreateAgentInitialValues | undefined {
  const { initialSetup, chiefDefaults } = input;
  if (!initialSetup && !chiefDefaults) return undefined;
  return mergeDraftInitialFields(initialSetup ?? {}, chiefDefaults ?? {});
}

export interface WorkspaceDraftAutoSubmitConfig {
  provider: string;
  model: string | null;
}

export function shouldAllowEmptyDraftText(input: {
  allowsEmptyAutoSubmit: boolean;
  attachments: readonly unknown[];
}): boolean {
  return input.allowsEmptyAutoSubmit || input.attachments.length > 0;
}

export function validateDraftSubmission(input: {
  text: string;
  allowsEmptyAutoSubmit: boolean;
  composerState: {
    providerDefinitions: unknown[];
    selectedProvider: string | null;
    isModelLoading: boolean;
    effectiveModelId: string | null;
    availableModels: unknown[];
  };
  autoSubmitConfig: WorkspaceDraftAutoSubmitConfig | null;
  workspaceDirectory: string | null;
  hasConnection: boolean;
}): string | null {
  const {
    text,
    allowsEmptyAutoSubmit,
    composerState,
    autoSubmitConfig,
    workspaceDirectory,
    hasConnection,
  } = input;
  const readiness = resolveSubmissionReadiness({
    text,
    allowsEmptyAutoSubmit,
    providerCount: composerState.providerDefinitions.length,
    selection: {
      provider: composerState.selectedProvider,
      modelId: composerState.effectiveModelId ?? "",
      availableModels: composerState.availableModels,
      isModelLoading: composerState.isModelLoading,
    },
    autoSubmitConfig,
    workspaceDirectory,
    hasConnection,
  });
  return readiness.ok ? null : (readiness.reason ?? null);
}

export function filterChiefProviders<T extends { id: string; supportsChief?: boolean }>(
  items: readonly T[],
  isChiefHomeWorkspace: boolean,
): T[] {
  if (!isChiefHomeWorkspace) {
    return items as T[];
  }
  return items.filter(
    (item) =>
      item.supportsChief === true ||
      (item.supportsChief === undefined && (item.id === "pi" || item.id === "opencode")),
  );
}
