import type {
  AgentMode,
  AgentModelDefinition,
  ProviderSnapshotEntry,
} from "@/protocol/agent-types";
import type { ScheduleSummary } from "@/protocol/schedule/types";
import type { FormPreferences } from "@/create-agent-preferences/preferences";
import { describe, expect, it } from "vitest";
import { buildProjectOptionId, type ScheduleProjectTarget } from "./schedule-project-targets";
import { openScheduleForm, type ScheduleFormSnapshot } from "./schedule-form-model";

type TestSchedule = ScheduleSummary & { serverId: string; serverName: string };

const HOSTS = [
  { serverId: "host-a", label: "Host A" },
  { serverId: "host-b", label: "Host B" },
] as const;

const MOCK_MODES: AgentMode[] = [{ id: "load-test", label: "Load test" }];

const HOST_A_MODELS: AgentModelDefinition[] = [
  {
    provider: "mock",
    id: "model-a",
    label: "Model A",
    isDefault: true,
  },
];

const HOST_B_MODELS: AgentModelDefinition[] = [
  {
    provider: "mock",
    id: "model-b",
    label: "Model B",
    aliases: ["model-b-legacy"],
    isDefault: true,
    defaultThinkingOptionId: "high",
    thinkingOptions: [
      { id: "low", label: "Low" },
      { id: "high", label: "High", isDefault: true },
    ],
  },
];

const THINKING_MODELS: AgentModelDefinition[] = [
  HOST_B_MODELS[0]!,
  {
    provider: "mock",
    id: "model-c",
    label: "Model C",
    defaultThinkingOptionId: "low",
    thinkingOptions: [
      { id: "low", label: "Low", isDefault: true },
      { id: "high", label: "High" },
    ],
  },
];

const ALL_MODELS = [...HOST_A_MODELS, ...HOST_B_MODELS];

function target(input: {
  serverId: string;
  projectKey: string;
  projectName: string;
  cwd: string;
  isGit?: boolean;
}): ScheduleProjectTarget {
  return {
    optionId: buildProjectOptionId(input.serverId, input.projectKey),
    serverId: input.serverId,
    serverName: input.serverId === "host-a" ? "Host A" : "Host B",
    projectViewKey: input.projectKey,
    projectName: input.projectName,
    cwd: input.cwd,
    isGit: input.isGit ?? true,
  };
}

const PROJECT_TARGETS = [
  target({
    serverId: "host-a",
    projectKey: "project-a",
    projectName: "Project A",
    cwd: "/repo/a",
  }),
  target({
    serverId: "host-b",
    projectKey: "project-b",
    projectName: "Project B",
    cwd: "/repo/b",
  }),
];

function scheduleOnHost(input: {
  serverId: string;
  serverName: string;
  cwd: string;
  model: string;
  thinkingOptionId?: string | null;
  cadence?: ScheduleSummary["cadence"];
}): TestSchedule {
  return {
    id: `schedule-${input.serverId}`,
    serverId: input.serverId,
    serverName: input.serverName,
    name: "Nightly",
    prompt: "Run the schedule",
    cadence: input.cadence ?? { type: "cron", expression: "0 9 * * *" },
    target: {
      type: "new-agent",
      config: {
        provider: "mock",
        cwd: input.cwd,
        model: input.model,
        modeId: "load-test",
        thinkingOptionId:
          input.thinkingOptionId === undefined ? "high" : (input.thinkingOptionId ?? undefined),
        archiveOnFinish: false,
        isolation: "worktree",
      },
    },
    status: "active",
    createdAt: "2026-07-01T00:00:00.000Z",
    updatedAt: "2026-07-01T00:00:00.000Z",
    revision: "original-revision",
    nextRunAt: "2026-07-02T00:00:00.000Z",
    lastRunAt: null,
    pausedAt: null,
    expiresAt: null,
    maxRuns: 3,
  };
}

function heartbeatOnHost(cadence: ScheduleSummary["cadence"]): TestSchedule {
  return {
    id: "heartbeat-host-a",
    serverId: "host-a",
    serverName: "Host A",
    name: "Babysit",
    prompt: "Check status",
    cadence,
    target: { type: "agent", agentId: "agent-1" },
    status: "active",
    createdAt: "2026-07-01T00:00:00.000Z",
    updatedAt: "2026-07-01T00:00:00.000Z",
    revision: "original-revision",
    nextRunAt: "2026-07-02T00:00:00.000Z",
    lastRunAt: null,
    pausedAt: null,
    expiresAt: null,
    maxRuns: null,
  };
}

function providerSnapshot(
  models: AgentModelDefinition[],
  status: ProviderSnapshotEntry["status"] = "ready",
): { entries: ProviderSnapshotEntry[] } {
  return {
    entries: [
      {
        provider: "mock",
        label: "Mock",
        status,
        enabled: true,
        fetchedAt: "2026-07-01T00:00:00.000Z",
        models,
        modes: MOCK_MODES,
        defaultModeId: "load-test",
      },
    ],
  };
}

function open(snapshot: Omit<ScheduleFormSnapshot, "hosts">) {
  return openScheduleForm({
    ...snapshot,
    hosts: HOSTS,
  });
}

function applyPreferences(form: ReturnType<typeof open>, preferences: FormPreferences) {
  form.applyPreferences(preferences);
}

describe("schedule form model", () => {
  it("opens edit from the schedule host snapshot and completes that host resolution", () => {
    const previous = open({
      mode: "edit",
      schedule: scheduleOnHost({
        serverId: "host-a",
        serverName: "Host A",
        cwd: "/repo/a",
        model: "model-a",
      }),
      defaults: { serverId: null, projectTargets: PROJECT_TARGETS, preferences: {} },
    });
    previous.applyProviderSnapshot("host-a", providerSnapshot(HOST_A_MODELS));
    previous.close();

    const form = open({
      mode: "edit",
      schedule: scheduleOnHost({
        serverId: "host-b",
        serverName: "Host B",
        cwd: "/repo/b",
        model: "model-b",
      }),
      defaults: { serverId: null, projectTargets: PROJECT_TARGETS, preferences: {} },
    });

    expect(form.getState()).toMatchObject({
      mode: "edit",
      selectedServerId: "host-b",
      workingDir: "/repo/b",
      selectedProvider: "mock",
      selectedModel: "model-b",
      selectedMode: "load-test",
      selectedThinkingOptionId: "high",
      projectDisplay: { label: "Project B" },
      selectedProjectOptionId: buildProjectOptionId("host-b", "project-b"),
      archiveOnFinish: false,
      isolation: "worktree",
      effectiveIsolation: "worktree",
      providerResolutionByServerId: { "host-b": "pending" },
      providerSnapshotRequest: {
        serverId: "host-b",
        cwd: "/repo/b",
      },
    });

    form.applyProviderSnapshot("host-b", providerSnapshot(HOST_B_MODELS));

    expect(form.getState()).toMatchObject({
      selectedServerId: "host-b",
      selectedModelDisplay: { label: "Model B" },
      selectedModeDisplay: { label: "Load test" },
      selectedThinkingDisplay: { label: "High" },
      providerResolutionByServerId: { "host-b": "complete" },
      providerSnapshotRequest: null,
    });
  });

  it("reconciles untouched thinking when a loading provider snapshot becomes ready", () => {
    const form = open({
      mode: "edit",
      schedule: scheduleOnHost({
        serverId: "host-b",
        serverName: "Host B",
        cwd: "/repo/b",
        model: "model-b",
        thinkingOptionId: null,
      }),
      defaults: { serverId: null, projectTargets: PROJECT_TARGETS, preferences: {} },
    });
    const loadingModel = { ...HOST_B_MODELS[0] };
    delete loadingModel.thinkingOptions;
    delete loadingModel.defaultThinkingOptionId;

    form.applyProviderSnapshot("host-b", providerSnapshot([loadingModel], "loading"));
    expect(form.getState().selectedThinkingOptionId).toBe("");

    form.applyProviderSnapshot("host-b", providerSnapshot(HOST_B_MODELS));

    expect(form.getState()).toMatchObject({
      selectedModel: "model-b",
      selectedThinkingOptionId: "high",
      selectedThinkingDisplay: { label: "High" },
    });

    form.setThinking("low");
    form.applyProviderSnapshot("host-b", providerSnapshot(HOST_B_MODELS));
    expect(form.getState().selectedThinkingOptionId).toBe("low");
  });

  it("preserves per-model thinking across model switches and snapshot updates", () => {
    const form = open({
      mode: "edit",
      schedule: scheduleOnHost({
        serverId: "host-b",
        serverName: "Host B",
        cwd: "/repo/b",
        model: "model-b-legacy",
        thinkingOptionId: "low",
      }),
      defaults: { serverId: null, projectTargets: PROJECT_TARGETS, preferences: {} },
    });
    form.applyProviderSnapshot("host-b", providerSnapshot(THINKING_MODELS));

    form.setModel("mock", "model-b");
    expect(form.getState().selectedThinkingOptionId).toBe("low");

    form.setThinking("high");
    form.setModel("mock", "model-c");
    expect(form.getState().selectedThinkingOptionId).toBe("low");

    form.setModel("mock", "model-b");
    expect(form.getState().selectedThinkingOptionId).toBe("high");

    form.setModel("mock", "model-b");
    expect(form.getState().selectedThinkingOptionId).toBe("high");

    form.applyProviderSnapshot("host-b", providerSnapshot(THINKING_MODELS));
    expect(form.getState().selectedThinkingOptionId).toBe("high");
  });

  it("opens create pristine after an edit instance closes", () => {
    const edit = open({
      mode: "edit",
      schedule: scheduleOnHost({
        serverId: "host-b",
        serverName: "Host B",
        cwd: "/repo/b",
        model: "model-b",
      }),
      defaults: { serverId: null, projectTargets: PROJECT_TARGETS, preferences: {} },
    });
    edit.close();

    const create = open({
      mode: "create",
      defaults: { serverId: "host-a", projectTargets: PROJECT_TARGETS, preferences: {} },
    });

    expect(create.getState()).toMatchObject({
      mode: "create",
      selectedServerId: "host-a",
      workingDir: "",
      selectedProvider: null,
      selectedModel: "",
      selectedMode: "",
      selectedThinkingOptionId: "",
      projectDisplay: null,
      selectedProjectOptionId: "",
      selectedModelDisplay: null,
      selectedThinkingDisplay: null,
      archiveOnFinish: true,
      isolation: "local",
      effectiveIsolation: "local",
      providerResolutionByServerId: {},
    });
  });

  it("derives the host to project to model disclosure chain from model state", () => {
    const form = open({
      mode: "create",
      defaults: { serverId: "host-a", projectTargets: PROJECT_TARGETS, preferences: {} },
    });

    expect(form.getState().disclosure).toEqual({
      showProjectField: true,
      showModelField: false,
      showThinkingField: false,
      showModeField: false,
      showIsolationField: false,
      showArchiveOnFinishField: false,
    });

    form.setProject(buildProjectOptionId("host-a", "project-a"), { label: "Project A" });

    expect(form.getState().disclosure).toEqual({
      showProjectField: true,
      showModelField: true,
      showThinkingField: false,
      showModeField: false,
      showIsolationField: true,
      showArchiveOnFinishField: true,
    });

    form.applyProviderSnapshot("host-a", providerSnapshot(HOST_B_MODELS));
    form.setModel("mock", "model-b");

    expect(form.getState().disclosure).toEqual({
      showProjectField: true,
      showModelField: true,
      showThinkingField: true,
      showModeField: true,
      showIsolationField: true,
      showArchiveOnFinishField: true,
    });
  });

  it("hides isolation unless the selected project can create a worktree", () => {
    const nonGitTarget = target({
      serverId: "host-a",
      projectKey: "plain-project",
      projectName: "Plain Project",
      cwd: "/tmp/plain",
      isGit: false,
    });
    const nonGit = open({
      mode: "create",
      defaults: { serverId: "host-a", projectTargets: [nonGitTarget], preferences: {} },
    });

    nonGit.setProject(nonGitTarget.optionId, { label: "Plain Project" });

    expect(nonGit.getState().disclosure).toMatchObject({
      showIsolationField: false,
      showArchiveOnFinishField: true,
    });
  });

  it("shows modes for providers without selectable models", () => {
    const form = open({
      mode: "create",
      defaults: { serverId: "host-a", projectTargets: PROJECT_TARGETS, preferences: {} },
    });

    form.setProject(buildProjectOptionId("host-a", "project-a"), { label: "Project A" });
    form.applyProviderSnapshot("host-a", providerSnapshot([]));
    form.setModel("mock", "");

    expect(form.getState()).toMatchObject({
      selectedProvider: "mock",
      selectedModel: "",
      disclosure: {
        showModeField: true,
        showThinkingField: false,
      },
    });
  });

  it("preserves stored worktree isolation until host resolution proves it unavailable", () => {
    const nonGitTarget = target({
      serverId: "host-b",
      projectKey: "plain-project",
      projectName: "Plain Project",
      cwd: "/repo/b",
      isGit: false,
    });
    const form = open({
      mode: "edit",
      schedule: scheduleOnHost({
        serverId: "host-b",
        serverName: "Host B",
        cwd: "/repo/b",
        model: "model-b",
      }),
      defaults: { serverId: null, projectTargets: [nonGitTarget], preferences: {} },
    });

    expect(form.getState()).toMatchObject({
      isolation: "worktree",
      effectiveIsolation: "worktree",
      canUseWorktreeIsolation: false,
      providerResolutionByServerId: { "host-b": "pending" },
    });

    form.applyProviderSnapshot("host-b", providerSnapshot(HOST_B_MODELS));

    expect(form.getState()).toMatchObject({
      isolation: "worktree",
      effectiveIsolation: "local",
      canUseWorktreeIsolation: false,
      providerResolutionByServerId: { "host-b": "complete" },
    });
  });

  it("displays a representable legacy interval without submitting a cadence change", () => {
    const form = open({
      mode: "edit",
      schedule: scheduleOnHost({
        serverId: "host-a",
        serverName: "Host A",
        cwd: "/repo/a",
        model: "model-a",
        cadence: { type: "every", everyMs: 60_000 },
      }),
      defaults: {
        serverId: null,
        projectTargets: PROJECT_TARGETS,
        preferences: {},
        timezone: "Europe/Madrid",
      },
    });

    expect(form.getState().cadence).toEqual({
      type: "cron",
      expression: "* * * * *",
      timezone: "Europe/Madrid",
    });
    form.setName("Renamed without touching cadence");

    expect(form.getState().submitCadence).toBeUndefined();
  });

  it("does not rewrite an unrepresentable legacy interval until cadence changes", () => {
    const originalCadence = { type: "every" as const, everyMs: 90 * 60_000 };
    const form = open({
      mode: "edit",
      schedule: scheduleOnHost({
        serverId: "host-a",
        serverName: "Host A",
        cwd: "/repo/a",
        model: "model-a",
        cadence: originalCadence,
      }),
      defaults: {
        serverId: null,
        projectTargets: PROJECT_TARGETS,
        preferences: {},
        timezone: "Europe/Madrid",
      },
    });

    expect(form.getState().cadence).toEqual({
      type: "cron",
      expression: "*/59 * * * *",
      timezone: "Europe/Madrid",
    });

    form.setName("Renamed without touching cadence");

    expect(form.getState().submitCadence).toBeUndefined();

    form.setCadence({
      type: "cron",
      expression: "0 9 * * *",
      timezone: "Europe/Madrid",
    });

    expect(form.getState().submitCadence).toEqual({
      type: "cron",
      expression: "0 9 * * *",
      timezone: "Europe/Madrid",
    });
  });

  it("requires a cron choice before updating a legacy heartbeat", () => {
    const form = open({
      mode: "edit",
      schedule: heartbeatOnHost({ type: "every", everyMs: 90 * 60_000 }),
      defaults: {
        serverId: null,
        projectTargets: PROJECT_TARGETS,
        preferences: {},
        timezone: "Europe/Madrid",
      },
    });

    expect(form.getState()).toMatchObject({
      targetKind: "agent",
      cadence: { type: "every", everyMs: 5_400_000 },
      submitCadence: undefined,
      canSubmit: false,
    });

    form.setCadence({ type: "cron", expression: "0 9 * * *", timezone: "Europe/Madrid" });

    expect(form.getState()).toMatchObject({
      submitCadence: { type: "cron", expression: "0 9 * * *", timezone: "Europe/Madrid" },
      canSubmit: true,
    });
  });

  it("blocks a new schedule with a numeric step and accepts a range step", () => {
    const form = open({
      mode: "create",
      defaults: { serverId: "host-a", projectTargets: PROJECT_TARGETS },
    });
    form.setPrompt("Run on a selected project.");
    form.setProject(buildProjectOptionId("host-a", "project-a"), { label: "Project A" });
    form.applyProviderSnapshot("host-a", providerSnapshot(HOST_A_MODELS));
    form.setModel("mock", "model-a");

    form.setCadence({ type: "cron", expression: "5/10 * * * *" });
    expect(form.getState()).toMatchObject({
      cadenceError: "Invalid minute step: use * or a range before /",
      canSubmit: false,
    });

    form.setCadence({ type: "cron", expression: "5-25/10 * * * *" });
    expect(form.getState()).toMatchObject({ cadenceError: null, canSubmit: true });
  });

  it("allows metadata edits to a legacy cadence and validates an explicit cadence edit", () => {
    const legacy = { type: "cron", expression: "5/10 * * * *" } as const;
    const form = open({
      mode: "edit",
      schedule: scheduleOnHost({
        serverId: "host-a",
        serverName: "Host A",
        cwd: "/repo/a",
        model: "model-a",
        cadence: legacy,
      }),
      defaults: { projectTargets: PROJECT_TARGETS },
    });
    form.applyProviderSnapshot("host-a", providerSnapshot(HOST_A_MODELS));
    form.setPrompt("Edited prompt");
    expect(form.getState()).toMatchObject({ canSubmit: true, submitCadence: undefined });

    form.setCadence(legacy);
    expect(form.getState()).toMatchObject({
      cadenceError: "Invalid minute step: use * or a range before /",
      canSubmit: false,
    });

    form.setCadence({ type: "cron", expression: "*/10 * * * *" });
    expect(form.getState()).toMatchObject({ cadenceError: null, canSubmit: true });
  });

  it("clears provider selection while resolving a different project", () => {
    const form = open({
      mode: "create",
      defaults: { serverId: "host-a", projectTargets: PROJECT_TARGETS, preferences: {} },
    });
    form.setPrompt("Run on a selected project.");
    form.setProject(buildProjectOptionId("host-a", "project-a"), { label: "Project A" });
    form.applyProviderSnapshot("host-a", providerSnapshot(HOST_A_MODELS));
    form.setModel("mock", "model-a");

    expect(form.getState()).toMatchObject({
      selectedServerId: "host-a",
      workingDir: "/repo/a",
      selectedProvider: "mock",
      selectedModel: "model-a",
      canSubmit: true,
    });

    form.setProject(buildProjectOptionId("host-b", "project-b"), { label: "Project B" });

    expect(form.getState()).toMatchObject({
      selectedServerId: "host-b",
      workingDir: "/repo/b",
      selectedProvider: null,
      selectedModel: "",
      modelSelectorProviders: [],
      canSubmit: false,
      providerResolutionByServerId: { "host-a": "complete", "host-b": "pending" },
      providerSnapshotRequest: { serverId: "host-b", cwd: "/repo/b" },
    });

    form.applyProviderSnapshot("host-b", providerSnapshot(HOST_B_MODELS));

    expect(form.getState()).toMatchObject({
      selectedServerId: "host-b",
      selectedProvider: null,
      selectedModel: "",
      providerResolutionByServerId: { "host-a": "complete", "host-b": "complete" },
      providerSnapshotRequest: null,
      modelSelectorProviders: [expect.objectContaining({ id: "mock", label: "Mock" })],
    });
  });

  it("applies new project targets without resetting selected values", () => {
    const projectA = PROJECT_TARGETS[0];
    const form = open({
      mode: "create",
      defaults: { serverId: "host-a", projectTargets: [projectA], preferences: {} },
    });
    form.setName("Draft name");
    form.setPrompt("Draft prompt");
    form.setProject(projectA.optionId, { label: "Project A" });

    form.applyProjectTargets([
      projectA,
      target({
        serverId: "host-a",
        projectKey: "project-c",
        projectName: "Project C",
        cwd: "/repo/c",
      }),
    ]);

    expect(form.getState()).toMatchObject({
      name: "Draft name",
      prompt: "Draft prompt",
      selectedServerId: "host-a",
      workingDir: "/repo/a",
      projectDisplay: { label: "Project A" },
      selectedProjectOptionId: projectA.optionId,
      projectOptions: [
        {
          id: projectA.optionId,
          value: projectA.optionId,
          label: "Project A",
          testID: "schedule-project-option-project-a",
        },
        {
          id: buildProjectOptionId("host-a", "project-c"),
          value: buildProjectOptionId("host-a", "project-c"),
          label: "Project C",
          testID: "schedule-project-option-project-c",
        },
      ],
    });
  });

  it("hydrates an edited schedule's project label when its host targets arrive", () => {
    const form = open({
      mode: "edit",
      schedule: scheduleOnHost({
        serverId: "host-b",
        serverName: "Host B",
        cwd: "/repo/b",
        model: "model-b",
      }),
      defaults: { serverId: null, projectTargets: [], preferences: {} },
    });

    expect(form.getState().projectDisplay).toEqual({ label: "/repo/b" });

    form.applyProjectTargets(PROJECT_TARGETS);

    expect(form.getState()).toMatchObject({
      projectDisplay: { label: "Project B" },
      selectedProjectOptionId: buildProjectOptionId("host-b", "project-b"),
    });
  });

  it("hydrates late create preferences without overwriting user changes or edited schedules", () => {
    const savedPreferences: FormPreferences = {
      provider: "mock",
      providerPreferences: {
        mock: {
          model: "model-b",
          mode: "load-test",
          thinkingByModel: { "model-b": "high" },
        },
      },
      isolation: "worktree",
    };

    const create = open({
      mode: "create",
      defaults: { serverId: "host-a", projectTargets: PROJECT_TARGETS, preferences: {} },
    });
    create.applyProviderSnapshot("host-a", providerSnapshot(ALL_MODELS));

    applyPreferences(create, savedPreferences);

    expect(create.getState()).toMatchObject({
      selectedProvider: "mock",
      selectedModel: "model-b",
      selectedMode: "load-test",
      selectedThinkingOptionId: "high",
      isolation: "worktree",
    });

    const userEdited = open({
      mode: "create",
      defaults: { serverId: "host-a", projectTargets: PROJECT_TARGETS, preferences: {} },
    });
    userEdited.applyProviderSnapshot("host-a", providerSnapshot(ALL_MODELS));
    userEdited.setModel("mock", "model-a");
    userEdited.setIsolation("local");

    applyPreferences(userEdited, savedPreferences);

    expect(userEdited.getState()).toMatchObject({
      selectedProvider: "mock",
      selectedModel: "model-a",
      isolation: "local",
    });

    const edit = open({
      mode: "edit",
      schedule: scheduleOnHost({
        serverId: "host-a",
        serverName: "Host A",
        cwd: "/repo/a",
        model: "model-a",
      }),
      defaults: { serverId: null, projectTargets: PROJECT_TARGETS, preferences: {} },
    });
    edit.applyProviderSnapshot("host-a", providerSnapshot(ALL_MODELS));

    applyPreferences(edit, { ...savedPreferences, isolation: "local" });

    expect(edit.getState()).toMatchObject({
      selectedProvider: "mock",
      selectedModel: "model-a",
      selectedMode: "load-test",
      isolation: "worktree",
    });
  });
});

it("keeps an edit on its original Host and reapplies only intentional changes to a reviewed base", () => {
  const read = scheduleOnHost({
    serverId: "host-a",
    serverName: "Host A",
    cwd: "/repo/a",
    model: "model-a",
  });
  const form = open({
    mode: "edit",
    schedule: read,
    defaults: { serverId: null, projectTargets: PROJECT_TARGETS, preferences: {} },
  });
  form.applyProviderSnapshot("host-a", providerSnapshot(HOST_A_MODELS));
  form.setName("My draft");
  form.setMaxRuns("");
  form.setHost("host-b");
  form.setProject(buildProjectOptionId("host-b", "project-b"), { label: "Project B" });
  expect(form.getState()).toMatchObject({ selectedServerId: "host-a", workingDir: "/repo/a" });
  expect(form.editPatch()).toEqual({
    id: read.id,
    expectedRevision: read.revision,
    name: "My draft",
    maxRuns: null,
  });
  form.reportConflict();
  form.applyHosts([...HOSTS]);
  expect(form.getState()).toMatchObject({ name: "My draft", canSubmit: false });
  expect(form.editPatch()).toBeNull();
  const latest = {
    ...read,
    revision: "latest",
    prompt: "Another author's prompt",
    name: "Other name",
    cadence: { type: "cron" as const, expression: "15 2 * * *", timezone: "Europe/Berlin" },
  };
  form.reviewLatest("host-b", latest);
  form.reviewLatest("host-a", { ...latest, id: "sibling" });
  expect(form.getState().latest).toBeNull();
  form.reviewLatest("host-a", latest);
  expect(form.getState()).toMatchObject({ canSubmit: false, name: "My draft", latest });
  form.reapply();
  expect(form.getState()).toMatchObject({
    name: "My draft",
    prompt: latest.prompt,
    cadence: latest.cadence,
    latest: null,
  });
  expect(form.editPatch()).toEqual({
    id: read.id,
    expectedRevision: "latest",
    name: "My draft",
    maxRuns: null,
  });
});
