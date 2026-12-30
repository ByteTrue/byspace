// Port of archive/expo-app:packages/app/src/components/schedules/schedule-form-sheet.tsx: the create / edit schedule sheet; DOM view.
// Converted from the Expo file by archive/expo-app:web/scripts/port/schedules.py; edit it directly.
import { useRetainedOpenProps } from "@/platform/use-retained-open-props";
import equal from "fast-deep-equal";
import {
  useCallback,
  useMemo,
  useSyncExternalStore,
  type ReactElement,
  type ReactNode,
  type ChangeEvent,
} from "react";
import { Brain, Folder, GitBranch } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { AgentProvider } from "@/protocol/agent-types";
import type { ScheduleCadence, ScheduleSummary } from "@/protocol/schedule/types";
import { useStoreWithEqualityFn } from "zustand/traditional";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { ComboboxItem } from "@/widgets/combobox";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";
import { CombinedModelSelector } from "@/provider-selection/combined-model-selector";
import { HostStatusDotSlot } from "@/hosts/host-picker";
import { Switch } from "@/ui/switch";
import { getProviderIcon } from "@/widgets/provider-icons";
import { ScheduleTiming } from "./schedule-timing";
import { CadenceEditor } from "@/schedules/cadence-editor";
import {
  SelectField,
  SelectFieldTrigger,
  type SelectFieldDisplay,
  type SelectFieldOption,
  type SelectFieldRenderOptionInput,
} from "@/widgets/select-field";
import { formatThinkingOptionLabel } from "@/agent-controls/labels";
import {
  mergeProviderPreferences,
  useFormPreferences,
  type FormPreferences,
} from "@/hooks/use-form-preferences";
import { useScheduleMutations } from "@/schedules/use-schedule-mutations";
import { useAggregatedAgents } from "@/hooks/use-aggregated-agents";
import { useProjects } from "@/hooks/use-projects";
import { DaemonRpcError } from "@/rpc/error";
import { useHosts, useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { useSessionStore } from "@/stores/session-store";
import { buildScheduleProjectTargets } from "@/schedules/schedule-project-targets";
import { useScheduleFormModel } from "@/schedules/use-schedule-form-model";
import { useScheduleFormProviderSnapshot } from "@/schedules/use-schedule-form-provider-snapshot";
import type {
  ScheduleFormDisplay,
  ScheduleFormHost,
  ScheduleFormModel,
  ScheduleFormSnapshot,
  ScheduleFormState,
} from "@/schedules/schedule-form-model";
import { toErrorMessage } from "@/lib/error-messages";
import { getDeviceTimeZone } from "@/lib/device-timezone";
import { Input } from "@/ui/input";
import { Field, FieldLabel } from "@/ui/field";
import { Textarea } from "@/ui/textarea";

export interface ScheduleFormSheetProps {
  serverId?: string;
  visible: boolean;
  onClose: () => void;
  mode: "create" | "edit";
  schedule?: ScheduleSummary;
  timing?: ScheduleSummary;
}

function parseMaxRuns(raw: string): number | null {
  const parsed = Number.parseInt(raw, 10);
  return Number.isFinite(parsed) && parsed > 0 ? parsed : null;
}

function requireCronCadence(
  cadence: Extract<ScheduleCadence, { type: "cron" }> | undefined,
): Extract<ScheduleCadence, { type: "cron" }> {
  if (!cadence) {
    throw new Error("Choose a cron cadence before creating this schedule");
  }
  return cadence;
}

function resolveCreateServerId(input: {
  mode: "create" | "edit";
  serverId: string | null | undefined;
  hosts: readonly ScheduleFormHost[];
}): string | null {
  if (input.mode === "edit") {
    return input.serverId ?? null;
  }
  if (input.serverId !== undefined) {
    return input.serverId;
  }
  if (input.hosts.length === 1) {
    return input.hosts[0]?.serverId ?? null;
  }
  return null;
}

function buildScheduleHostOptionTestId(serverId: string): string {
  return `schedule-host-option-${serverId}`;
}

function buildThinkingOptionTestId(optionId: string): string {
  return `schedule-thinking-option-${optionId}`;
}

function openKey(props: ScheduleFormSheetProps): string {
  if (props.mode === "edit") {
    return `edit:${props.serverId ?? ""}:${props.schedule?.id ?? ""}`;
  }
  return `create:${props.serverId ?? ""}`;
}

function selectScheduleHosts(
  hosts: readonly { serverId: string; label: string }[],
): (state: ReturnType<typeof useSessionStore.getState>) => ScheduleFormHost[] {
  return (_state) => hosts.map((host) => ({ serverId: host.serverId, label: host.label }));
}

function buildSnapshot(input: {
  mode: "create" | "edit";
  serverId: string | undefined;
  schedule: ScheduleSummary | undefined;
  hosts: readonly ScheduleFormHost[];
  projectTargets: ReturnType<typeof buildScheduleProjectTargets>;
  preferences: FormPreferences;
  timezone: string;
}): ScheduleFormSnapshot {
  const schedule = input.schedule
    ? { ...input.schedule, serverId: input.serverId, serverName: undefined }
    : undefined;
  return {
    mode: input.mode,
    schedule,
    hosts: input.hosts,
    defaults: {
      serverId: resolveCreateServerId({
        mode: input.mode,
        serverId: input.serverId,
        hosts: input.hosts,
      }),
      projectTargets: input.projectTargets,
      preferences: input.preferences,
      timezone: input.timezone,
    },
  };
}

function updateSelectionPreferences(input: {
  preferences: FormPreferences;
  provider: AgentProvider;
  model: string;
  mode: string;
  thinkingOptionId: string;
  isolation: "local" | "worktree";
}): FormPreferences {
  const model = input.model.trim();
  const mode = input.mode.trim();
  const thinkingOptionId = input.thinkingOptionId.trim();
  return {
    ...mergeProviderPreferences({
      preferences: input.preferences,
      provider: input.provider,
      updates: {
        model: model || undefined,
        mode: mode || undefined,
        ...(model && thinkingOptionId ? { thinkingByModel: { [model]: thinkingOptionId } } : {}),
      },
    }),
    isolation: input.isolation,
  };
}

export function ScheduleFormSheet(props: ScheduleFormSheetProps): ReactElement | null {
  const { retained, generation, release } = useRetainedOpenProps(props);
  if (!retained) {
    return null;
  }
  return (
    <OpenScheduleFormSheet
      key={`${openKey(retained)}:${generation}`}
      {...retained}
      visible={props.visible}
      onClose={props.onClose}
      onDismiss={release}
    />
  );
}

function OpenScheduleFormSheet({
  serverId,
  visible,
  onClose,
  onDismiss,
  timing,
  mode,
  schedule,
}: ScheduleFormSheetProps & { onDismiss: () => void }): ReactElement {
  const { t } = useTranslation();
  const { projects } = useProjects();
  const hostProfiles = useHosts();
  const hosts = useStoreWithEqualityFn(
    useSessionStore,
    useMemo(() => selectScheduleHosts(hostProfiles), [hostProfiles]),
    equal,
  );
  const { preferences, updatePreferences } = useFormPreferences();
  const projectTargets = useMemo(() => buildScheduleProjectTargets(projects), [projects]);
  const timezone = useMemo(getDeviceTimeZone, []);
  const snapshot = useMemo(
    () =>
      buildSnapshot({
        mode,
        serverId,
        schedule,
        hosts,
        projectTargets,
        preferences,
        timezone,
      }),
    [hosts, mode, preferences, projectTargets, schedule, serverId, timezone],
  );
  const model = useScheduleFormModel(snapshot);
  const state = useSyncExternalStore(model.subscribe, model.getState, model.getState);
  const providerSnapshot = useScheduleFormProviderSnapshot(model, state);
  const { agents } = useAggregatedAgents({ includeArchived: true });
  const mutationServerId = state.selectedServerId ?? serverId ?? "";
  const connected = useHostRuntimeIsConnected(mutationServerId);
  const { createSchedule, updateSchedule, isCreating, isUpdating, inspectSchedule, isInspecting } =
    useScheduleMutations({
      serverId: mutationServerId,
    });

  const isSubmitting = isCreating || isUpdating || isInspecting;
  const canSubmit = state.canSubmit && !isSubmitting && (mode === "create" || connected);
  const agentTargetLabel = useMemo(() => {
    if (!schedule || schedule.target.type !== "agent") {
      return null;
    }
    const { agentId } = schedule.target;
    const agent = agents.find(
      (entry) => entry.serverId === (state.selectedServerId ?? serverId) && entry.id === agentId,
    );
    if (!agent) {
      return t("agentHeartbeats.unavailableAgent");
    }
    return agent.title?.trim() || t("agentHeartbeats.untitled");
  }, [agents, schedule, serverId, state.selectedServerId, t]);

  const persistPreferences = useCallback(async () => {
    const provider = state.selectedProvider;
    if (!provider) {
      return;
    }
    await updatePreferences((current) =>
      updateSelectionPreferences({
        preferences: current,
        provider,
        model: state.selectedModel,
        mode: state.selectedMode,
        thinkingOptionId: state.selectedThinkingOptionId,
        isolation: state.isolation,
      }),
    );
  }, [
    state.isolation,
    state.selectedMode,
    state.selectedModel,
    state.selectedProvider,
    state.selectedThinkingOptionId,
    updatePreferences,
  ]);

  const submitNewAgent = useCallback(async (): Promise<boolean> => {
    const provider = state.selectedProvider;
    const cwd = state.workingDir.trim();
    if (!provider || !cwd) {
      return false;
    }

    await persistPreferences();
    const maxRuns = parseMaxRuns(state.maxRuns);
    await createSchedule({
      prompt: state.prompt.trim(),
      name: state.name.trim() || undefined,
      cadence: requireCronCadence(state.submitCadence),
      target: {
        type: "new-agent",
        config: {
          provider,
          cwd,
          model: state.selectedModel || undefined,
          modeId: state.selectedMode || undefined,
          thinkingOptionId: state.selectedThinkingOptionId || undefined,
          ...(state.submitArchiveOnFinish !== undefined
            ? { archiveOnFinish: state.submitArchiveOnFinish }
            : {}),
          ...(state.submitIsolation !== undefined ? { isolation: state.submitIsolation } : {}),
          title: state.name.trim() || undefined,
        },
      },
      ...(maxRuns != null ? { maxRuns } : {}),
    });
    return true;
  }, [createSchedule, persistPreferences, state]);

  const showError = useCallback(
    (error: unknown) => {
      if (error instanceof DaemonRpcError) {
        if (error.code === "schedule_edit_conflict") {
          model.reportConflict();
          return;
        }
        model.setSubmitError(
          error.code === "access_denied" || error.code === "permission_denied"
            ? t("scheduleEditor.denied")
            : error.detail,
        );
        return;
      }
      model.setSubmitError(toErrorMessage(error));
    },
    [model, t],
  );

  const reviewLatest = useCallback(async () => {
    if (!state.editBase || isSubmitting) return;
    model.setSubmitError(null);
    try {
      const latest = await inspectSchedule(state.editBase.id);
      model.reviewLatest(mutationServerId, latest);
    } catch (error) {
      showError(error);
    }
  }, [inspectSchedule, isSubmitting, model, mutationServerId, showError, state.editBase]);

  const handleSubmit = useCallback(async () => {
    if (!canSubmit) return;
    model.setSubmitError(null);
    try {
      if (mode === "edit") {
        const patch = model.editPatch();
        if (!patch) return;
        if (patch.newAgentConfig) await persistPreferences();
        await updateSchedule(patch);
      } else if (!(await submitNewAgent())) return;
      onClose();
    } catch (error) {
      showError(error);
    }
  }, [
    canSubmit,
    mode,
    model,
    onClose,
    persistPreferences,
    showError,
    submitNewAgent,
    updateSchedule,
  ]);

  const handleSubmitPress = useCallback(() => {
    void handleSubmit();
  }, [handleSubmit]);

  const header = useMemo<SheetHeader>(() => {
    if (mode !== "edit") {
      return { title: "New schedule" };
    }
    return {
      title: schedule?.target.type === "agent" ? t("agentHeartbeats.editTitle") : "Edit schedule",
    };
  }, [mode, schedule?.target.type, t]);

  const offline = mode === "edit" && !connected;
  const latest = state.latest;
  const footer = useMemo(
    () => (
      <div className="flex min-w-0 flex-1 flex-col gap-2">
        {state.conflict && !offline ? (
          <>
            <span role="alert" className="text-sm">
              {t("scheduleEditor.changed")}
            </span>
            {latest ? <LatestSchedule schedule={latest} /> : null}
            <Button
              variant="outline"
              disabled={isSubmitting}
              onClick={latest ? model.reapply : reviewLatest}
            >
              {isInspecting ? <Spinner data-icon="inline-start" /> : null}
              {latest ? t("scheduleEditor.reapply") : t("scheduleEditor.review")}
            </Button>
          </>
        ) : null}
        {offline || state.submitError ? (
          <span role="alert" className="text-sm text-destructive">
            {offline ? t("scheduleEditor.offline") : state.submitError}
          </span>
        ) : null}
        <div className="flex flex-wrap justify-end gap-2">
          <Button variant="secondary" onClick={onClose} disabled={isSubmitting}>
            {state.conflict ? t("scheduleEditor.discard") : t("common.actions.cancel")}
          </Button>
          <Button
            variant="default"
            onClick={handleSubmitPress}
            data-testid="schedule-form-submit"
            disabled={!canSubmit}
          >
            {isCreating || isUpdating ? <Spinner data-icon="inline-start" /> : null}
            {mode === "edit" ? t("agentHeartbeats.save") : "Create schedule"}
          </Button>
        </div>
      </div>
    ),
    [
      state.conflict,
      state.submitError,
      latest,
      model,
      reviewLatest,
      isSubmitting,
      isInspecting,
      isCreating,
      isUpdating,
      offline,
      canSubmit,
      handleSubmitPress,
      mode,
      onClose,
      t,
    ],
  );

  return (
    <AdaptiveModalSheet
      header={header}
      visible={visible}
      onClose={onClose}
      onDismiss={onDismiss}
      footer={footer}
      testID="schedule-form-sheet"
    >
      {schedule?.target.type === "new-agent" && (
        <ScheduleTiming schedule={timing} offline={offline} />
      )}
      <ScheduleFormFields
        key={state.editBase?.revision}
        model={model}
        state={state}
        providerSnapshot={providerSnapshot}
        agentTargetLabel={agentTargetLabel}
        mutationServerId={mutationServerId}
      />
    </AdaptiveModalSheet>
  );
}

function LatestSchedule({ schedule }: { schedule: ScheduleSummary }) {
  const { t } = useTranslation();
  const { target, cadence } = schedule;
  const config = target.type === "new-agent" ? target.config : null;
  return (
    <section
      data-testid="schedule-latest"
      className="max-h-[22dvh] overflow-auto rounded-md border p-2 text-sm wrap-anywhere"
    >
      <strong>{t("scheduleEditor.latest")}</strong>
      {schedule.name ? <p>{schedule.name}</p> : null}
      <p className="whitespace-pre-wrap">{schedule.prompt}</p>
      <p>
        {cadence.type === "cron"
          ? cadence.expression + " · " + (cadence.timezone ?? "UTC")
          : cadence.everyMs + " ms"}
      </p>
      {config ? (
        <>
          <p>{config.cwd}</p>
          <p>
            {[
              config.provider,
              config.model,
              config.modeId,
              config.thinkingOptionId,
              config.isolation ?? "local",
              config.archiveOnFinish === false
                ? t("scheduleEditor.keep")
                : t("scheduleEditor.archive"),
            ]
              .filter(Boolean)
              .join(" · ")}
          </p>
        </>
      ) : null}
      <p>
        {t("scheduleEditor.runs", { countLabel: schedule.maxRuns ?? "∞" })}
        {schedule.expiresAt ? " · " + schedule.expiresAt : ""}
      </p>
    </section>
  );
}

interface ScheduleFormFieldsProps {
  model: ScheduleFormModel;
  state: ScheduleFormState;
  providerSnapshot: ReturnType<typeof useScheduleFormProviderSnapshot>;
  agentTargetLabel: string | null;
  mutationServerId: string;
}

function ScheduleFormFields({
  model,
  state,
  providerSnapshot,
  agentTargetLabel,
  mutationServerId,
}: ScheduleFormFieldsProps): ReactElement {
  const handleMaxRunsInput = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => model.setMaxRuns(event.target.value),
    [model],
  );
  const handlePromptInput = useCallback(
    (event: ChangeEvent<HTMLTextAreaElement>) => model.setPrompt(event.target.value),
    [model],
  );
  const handleNameInput = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => model.setName(event.target.value),
    [model],
  );
  if (state.targetKind === "agent") {
    return (
      <>
        <ScheduleAgentTargetField label={agentTargetLabel} />
        <CadenceEditor
          value={state.cadence}
          onChange={model.setCadence}
          error={state.cadenceError ?? undefined}
        />
      </>
    );
  }

  return (
    <>
      <Field>
        <FieldLabel>Name</FieldLabel>
        <Input
          data-testid="schedule-name-input"
          aria-label="Schedule name"
          defaultValue={state.name}
          onChange={handleNameInput}
          placeholder="Optional"
          autoCapitalize="none"
          autoCorrect="off"
        />
      </Field>

      <Field>
        <FieldLabel>Prompt</FieldLabel>
        <Textarea
          data-testid="schedule-prompt-input"
          aria-label="Prompt"
          defaultValue={state.prompt}
          onChange={handlePromptInput}
          placeholder="What should the agent do each run?"
          rows={4}
        />
      </Field>

      <ScheduleTargetFields
        model={model}
        state={state}
        providerSnapshot={providerSnapshot}
        agentTargetLabel={null}
        mutationServerId={mutationServerId}
      />

      <CadenceEditor
        value={state.cadence}
        onChange={model.setCadence}
        error={state.cadenceError ?? undefined}
      />

      <Field>
        <FieldLabel>Max runs</FieldLabel>
        <Input
          data-testid="schedule-max-runs-input"
          aria-label="Max runs"
          defaultValue={state.maxRuns}
          onChange={handleMaxRunsInput}
          placeholder="Unlimited"
          inputMode="numeric"
        />
      </Field>
    </>
  );
}

interface ScheduleTargetFieldsProps {
  model: ScheduleFormModel;
  state: ScheduleFormState;
  providerSnapshot: ReturnType<typeof useScheduleFormProviderSnapshot>;
  agentTargetLabel: string | null;
  mutationServerId: string;
}

function ScheduleTargetFields({
  model,
  state,
  providerSnapshot,
  agentTargetLabel,
  mutationServerId,
}: ScheduleTargetFieldsProps): ReactElement {
  const hostOptions = useMemo<SelectFieldOption<string>[]>(
    () =>
      state.hosts.map((host) => ({
        id: host.serverId,
        value: host.serverId,
        label: host.label,
        testID: buildScheduleHostOptionTestId(host.serverId),
      })),
    [state.hosts],
  );
  const selectedHost = state.hosts.find((host) => host.serverId === state.selectedServerId) ?? null;
  const selectedHostDisplay = useMemo<SelectFieldDisplay | null>(() => {
    if (selectedHost) {
      return { label: selectedHost.label };
    }
    if (state.selectedServerId) {
      return { label: state.selectedServerId };
    }
    return null;
  }, [selectedHost, state.selectedServerId]);
  const projectOptions = state.projectOptions;
  const modeOptions = useMemo<SelectFieldOption<string>[]>(
    () =>
      state.modeOptions.map((option) => ({
        id: option.id,
        value: option.id,
        label: option.label,
      })),
    [state.modeOptions],
  );
  const thinkingOptions = useMemo<SelectFieldOption<string>[]>(
    () =>
      state.availableThinkingOptions.map((option) => ({
        id: option.id,
        value: option.id,
        label: formatThinkingOptionLabel(option),
        testID: buildThinkingOptionTestId(option.id),
      })),
    [state.availableThinkingOptions],
  );
  const handleSelectHost = useCallback(
    (nextServerId: string) => {
      model.setHost(nextServerId);
    },
    [model],
  );
  const handleSelectProject = useCallback(
    (optionId: string, display: ScheduleFormDisplay) => {
      model.setProject(optionId, display);
    },
    [model],
  );
  const handleSelectModel = useCallback(
    (provider: AgentProvider, modelId: string) => {
      model.setModel(provider, modelId);
    },
    [model],
  );
  const handleSelectMode = useCallback(
    (modeId: string) => {
      model.setSessionMode(modeId);
    },
    [model],
  );
  const handleSelectThinking = useCallback(
    (thinkingOptionId: string) => {
      model.setThinking(thinkingOptionId);
    },
    [model],
  );
  const handleModelOpen = useCallback(() => {
    providerSnapshot.refetchIfStale(state.selectedProvider);
  }, [providerSnapshot, state.selectedProvider]);
  const handleRetryProvider = useCallback(
    (provider: AgentProvider) => {
      void providerSnapshot.refresh([provider]);
    },
    [providerSnapshot],
  );
  const renderHostOption = useCallback(
    (input: SelectFieldRenderOptionInput<string>) => <HostOptionItem {...input} />,
    [],
  );
  const renderProjectOption = useCallback(
    (input: SelectFieldRenderOptionInput<string>) => <ProjectOptionItem {...input} />,
    [],
  );
  const renderThinkingOption = useCallback(
    (input: SelectFieldRenderOptionInput<string>) => <ThinkingOptionItem {...input} />,
    [],
  );
  const modelTriggerLeading = useMemo(
    () => <ProviderGlyph provider={state.selectedProvider} serverId={state.selectedServerId} />,
    [state.selectedProvider, state.selectedServerId],
  );
  const renderModelTrigger = useCallback(
    ({
      selectedModelLabel,
    }: {
      selectedModelLabel: string;
      onPress: () => void;
      disabled: boolean;
      isOpen: boolean;
    }): ReactNode => {
      const displayLabel = state.selectedModelDisplay?.label ?? selectedModelLabel;
      return (
        <SelectFieldTrigger
          label={displayLabel}
          isPlaceholder={!state.selectedModel}
          placeholder={displayLabel}
          leading={modelTriggerLeading}
          testID="schedule-model-trigger"
        />
      );
    },
    [modelTriggerLeading, state.selectedModel, state.selectedModelDisplay],
  );

  if (state.targetKind === "agent") {
    return <ScheduleAgentTargetField label={agentTargetLabel} />;
  }

  return (
    <>
      {state.mode === "edit" || state.hosts.length > 1 ? (
        <SelectField
          label="Host"
          value={state.selectedServerId}
          selectedDisplay={selectedHostDisplay}
          options={hostOptions}
          onChange={handleSelectHost}
          placeholder="Select host"
          emptyText="No hosts found"
          disabled={state.mode === "edit"}
          searchable={false}
          title="Host"
          triggerTestID="schedule-host-trigger"
          renderOption={renderHostOption}
        />
      ) : null}

      {state.disclosure.showProjectField ? (
        <SelectField
          label="Project"
          value={state.selectedProjectOptionId || null}
          selectedDisplay={state.projectDisplay}
          options={projectOptions}
          onChange={handleSelectProject}
          placeholder="Select project"
          emptyText="No projects found"
          disabled={!state.selectedServerId}
          hint={!state.selectedServerId ? "Choose a host first." : undefined}
          searchable
          searchPlaceholder="Search projects..."
          title="Select project"
          triggerTestID="schedule-project-trigger"
          renderOption={renderProjectOption}
        />
      ) : null}

      {state.disclosure.showModelField ? (
        <Field>
          <FieldLabel>Model</FieldLabel>
          <CombinedModelSelector
            providers={state.modelSelectorProviders}
            selectedProvider={state.selectedProvider ?? ""}
            selectedModel={state.selectedModel}
            onSelect={handleSelectModel}
            isLoading={providerSnapshot.isLoading || providerSnapshot.isFetching}
            renderTrigger={renderModelTrigger}
            triggerFill
            serverId={mutationServerId}
            disabled={!state.selectedServerId}
            onOpen={handleModelOpen}
            onRetryProvider={handleRetryProvider}
            isRetryingProvider={providerSnapshot.isRefreshing}
          />
        </Field>
      ) : null}

      {state.disclosure.showThinkingField ? (
        <SelectField
          label="Thinking"
          value={state.selectedThinkingOptionId || null}
          selectedDisplay={state.selectedThinkingDisplay}
          options={thinkingOptions}
          onChange={handleSelectThinking}
          placeholder="Select thinking"
          emptyText="No thinking options found"
          searchable={thinkingOptions.length > 6}
          title="Select thinking"
          triggerTestID="schedule-thinking-trigger"
          renderOption={renderThinkingOption}
        />
      ) : null}

      {state.disclosure.showModeField ? (
        <SelectField
          label="Mode"
          value={state.selectedMode || null}
          selectedDisplay={state.selectedModeDisplay}
          options={modeOptions}
          onChange={handleSelectMode}
          placeholder="Default mode"
          emptyText="No modes found"
          disabled={modeOptions.length === 0}
          hint={modeOptions.length === 0 ? "No modes are available for this model." : undefined}
          searchable={modeOptions.length > 6}
          title="Select mode"
          triggerTestID="schedule-mode-trigger"
        />
      ) : null}

      {state.disclosure.showIsolationField ? (
        <ScheduleIsolationField model={model} state={state} />
      ) : null}

      {state.disclosure.showArchiveOnFinishField ? (
        <Field>
          <FieldLabel>Archive on finish</FieldLabel>
          <Switch
            checked={state.archiveOnFinish}
            onCheckedChange={model.setArchiveOnFinish}
            aria-label="Archive on finish"
            data-testid="schedule-archive-on-finish-switch"
          />
        </Field>
      ) : null}
    </>
  );
}

function ScheduleIsolationField({
  model,
  state,
}: {
  model: ScheduleFormModel;
  state: ScheduleFormState;
}): ReactElement {
  const { t } = useTranslation();
  const options = useMemo<SelectFieldOption<"local" | "worktree">[]>(
    () => [
      {
        id: "local",
        value: "local",
        label: t("newWorkspace.isolation.local"),
        testID: "schedule-isolation-local",
      },
      {
        id: "worktree",
        value: "worktree",
        label: t("newWorkspace.isolation.worktree"),
        testID: "schedule-isolation-worktree",
      },
    ],
    [t],
  );
  const selectedDisplay = useMemo<SelectFieldDisplay>(
    () => ({
      label:
        state.effectiveIsolation === "worktree"
          ? t("newWorkspace.isolation.worktree")
          : t("newWorkspace.isolation.local"),
    }),
    [state.effectiveIsolation, t],
  );
  const triggerLeading = useMemo(
    () => (
      <span className="flex size-[18px] items-center justify-center text-muted-foreground">
        {state.effectiveIsolation === "worktree" ? <GitBranch size={16} /> : <Folder size={16} />}
      </span>
    ),
    [state.effectiveIsolation],
  );
  const handleSelectIsolation = useCallback(
    (value: "local" | "worktree") => {
      model.setIsolation(value);
    },
    [model],
  );
  const renderIsolationOption = useCallback(
    (input: SelectFieldRenderOptionInput<"local" | "worktree">) => (
      <IsolationOptionItem {...input} />
    ),
    [],
  );

  return (
    <SelectField
      label="Isolation"
      value={state.effectiveIsolation}
      selectedDisplay={selectedDisplay}
      options={options}
      onChange={handleSelectIsolation}
      placeholder="Select isolation"
      emptyText="No isolation options found"
      searchable={false}
      title="Isolation"
      testID="schedule-isolation"
      triggerTestID="schedule-isolation-trigger"
      triggerLeading={triggerLeading}
      renderOption={renderIsolationOption}
    />
  );
}

function ScheduleAgentTargetField({ label }: { label: string | null }): ReactElement {
  const { t } = useTranslation();
  return (
    <Field>
      <FieldLabel>{t("agentHeartbeats.target")}</FieldLabel>
      <Input value={label ?? ""} readOnly data-testid="schedule-agent-target" />
    </Field>
  );
}

function IsolationOptionItem({
  option,
  selected,
  active,
  onPress,
}: SelectFieldRenderOptionInput<"local" | "worktree">): ReactElement {
  const leadingSlot = useMemo(
    () => (
      <span className="flex size-[18px] items-center justify-center text-muted-foreground">
        {option.value === "worktree" ? <GitBranch size={16} /> : <Folder size={16} />}
      </span>
    ),
    [option.value],
  );

  return (
    <ComboboxItem
      testID={option.testID}
      label={option.label}
      selected={selected}
      active={active}
      onPress={onPress}
      leadingSlot={leadingSlot}
    />
  );
}

function HostOptionItem({
  option,
  selected,
  active,
  onPress,
}: SelectFieldRenderOptionInput<string>): ReactElement {
  const leadingSlot = useMemo(() => <HostStatusDotSlot serverId={option.value} />, [option.value]);

  return (
    <ComboboxItem
      testID={option.testID}
      label={option.label}
      selected={selected}
      active={active}
      onPress={onPress}
      leadingSlot={leadingSlot}
    />
  );
}

function ProjectOptionItem({
  option,
  selected,
  active,
  onPress,
}: SelectFieldRenderOptionInput<string>): ReactElement {
  const leadingSlot = useMemo(
    () => (
      <span className="flex size-[18px] items-center justify-center text-muted-foreground">
        <Folder size={16} />
      </span>
    ),
    [],
  );

  return (
    <ComboboxItem
      testID={option.testID}
      label={option.label}
      selected={selected}
      active={active}
      onPress={onPress}
      leadingSlot={leadingSlot}
    />
  );
}

function ThinkingOptionItem({
  option,
  selected,
  active,
  onPress,
}: SelectFieldRenderOptionInput<string>): ReactElement {
  const leadingSlot = useMemo(
    () => (
      <span className="flex size-[18px] items-center justify-center text-muted-foreground">
        <Brain size={16} />
      </span>
    ),
    [],
  );

  return (
    <ComboboxItem
      testID={option.testID}
      label={option.label}
      selected={selected}
      active={active}
      onPress={onPress}
      leadingSlot={leadingSlot}
    />
  );
}

function ProviderGlyph({
  provider,
  serverId,
}: {
  provider: string | null;
  serverId: string | null;
}): ReactElement | null {
  if (!provider) {
    return null;
  }
  const Icon = getProviderIcon(provider, serverId);
  return (
    <span className="flex text-muted-foreground">
      <Icon size={16} color="currentColor" />
    </span>
  );
}
