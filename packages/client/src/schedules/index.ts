import type {
  ScheduleCadence,
  ScheduleRun,
  ScheduleSummary,
  StoredSchedule,
} from "@getpaseo/protocol/schedule/types";
import type {
  CreateScheduleOptions,
  DaemonClient,
  UpdateScheduleOptions,
} from "../daemon-client.js";
import type { BySpaceAgentConfig } from "../index.js";
import { parseProviderModel } from "../provider-model/index.js";
import { toRequestOptions, type BySpaceRequestOptions } from "../request-options/index.js";

/** A schedule without its run history. */
export type BySpaceScheduleSummary = ScheduleSummary;
/** A schedule with its run history. */
export type BySpaceSchedule = StoredSchedule;
export type BySpaceScheduleRun = ScheduleRun;
/** `every` appears only on schedules stored by older clients. New writes take `cron`. */
export type BySpaceScheduleCadence = ScheduleCadence;

type CronCadence = Extract<BySpaceScheduleCadence, { type: "cron" }>;

/** Keeps a reused agent config or wire object from carrying a field the call would drop. */
type Unsupported<K extends string> = Partial<Record<K, never>>;

type NewAgentConfig = Pick<
  BySpaceAgentConfig,
  "provider" | "modeId" | "thinkingOptionId" | "options" | "systemPrompt" | "mcpServers"
> &
  Unsupported<"model" | "providerOptions" | "featureValues" | "toolPolicy"> & {
    cwd: string;
    title?: string | null;
    /** Archive the run's workspace when it finishes. Defaults to `true`. */
    archiveOnFinish?: boolean;
    isolation?: "local" | "worktree";
  };

type NewAgentConfigPatch = Unsupported<
  | "model"
  | "options"
  | "providerOptions"
  | "featureValues"
  | "systemPrompt"
  | "mcpServers"
  | "toolPolicy"
  | "title"
> & {
  /** Provider and model in `provider/model` format. */
  provider?: string;
  /** `null` returns to the provider default. */
  modeId?: string | null;
  /** `null` returns to the provider default. */
  thinkingOptionId?: string | null;
  cwd?: string;
  archiveOnFinish?: boolean;
  isolation?: "local" | "worktree";
};

/** What a run drives: an existing agent, or a new one created for each run. */
export type BySpaceScheduleTarget =
  | { type: "agent"; agentId: string }
  | { type: "new-agent"; config: NewAgentConfig };

export interface BySpaceScheduleCreateOptions extends BySpaceRequestOptions {
  prompt: string;
  name?: string;
  /** A cron expression without a `timezone` runs in UTC. */
  cadence: CronCadence;
  target: BySpaceScheduleTarget;
  maxRuns?: number;
  /** ISO 8601 timestamp. */
  expiresAt?: string;
  /** Also run now, without waiting for the first cron match. */
  runOnCreate?: boolean;
}

/** Fields you omit keep their value. `null` clears `name`, `maxRuns` or `expiresAt`. */
export interface BySpaceScheduleUpdateOptions extends BySpaceRequestOptions {
  name?: string | null;
  prompt?: string;
  /** Without a `timezone`, a cron schedule keeps the one it has. */
  cadence?: CronCadence;
  /** Only for a schedule with a `new-agent` target. */
  newAgentConfig?: NewAgentConfigPatch;
  maxRuns?: number | null;
  expiresAt?: string | null;
}

/** Every call rejects when the host refuses it, including for an unknown schedule id. */
export interface BySpaceScheduleActions {
  list(options?: BySpaceRequestOptions): Promise<BySpaceScheduleSummary[]>;
  inspect(scheduleId: string, options?: BySpaceRequestOptions): Promise<BySpaceSchedule | null>;
  logs(scheduleId: string, options?: BySpaceRequestOptions): Promise<BySpaceScheduleRun[]>;
  create(options: BySpaceScheduleCreateOptions): Promise<BySpaceScheduleSummary>;
  update(scheduleId: string, patch: BySpaceScheduleUpdateOptions): Promise<BySpaceSchedule>;
  pause(scheduleId: string, options?: BySpaceRequestOptions): Promise<BySpaceScheduleSummary>;
  resume(scheduleId: string, options?: BySpaceRequestOptions): Promise<BySpaceScheduleSummary>;
  delete(scheduleId: string, options?: BySpaceRequestOptions): Promise<void>;
  /**
   * Runs the schedule now and resolves when that run ends. Waits without a deadline unless
   * `timeoutMs` is set. A failed run resolves; read its `status` and `error` from `runs`.
   */
  runOnce(scheduleId: string, options?: BySpaceRequestOptions): Promise<BySpaceSchedule>;
}

export function createScheduleActions(client: DaemonClient): BySpaceScheduleActions {
  const target = (scheduleId: string, options: BySpaceRequestOptions | undefined) => ({
    id: scheduleId,
    ...toRequestOptions(options),
  });
  return {
    list: async (options) => {
      const { requestId, timeout } = toRequestOptions(options);
      return accepted(await client.scheduleList(requestId, timeout)).schedules;
    },
    inspect: async (scheduleId, options) =>
      accepted(await client.scheduleInspect(target(scheduleId, options))).schedule,
    logs: async (scheduleId, options) =>
      accepted(await client.scheduleLogs(target(scheduleId, options))).runs,
    create: async ({ requestId, timeoutMs, target: runTarget, ...schedule }) => {
      requireCron(schedule.cadence);
      return returnedSchedule(
        await client.scheduleCreate({
          ...schedule,
          target: toDaemonTarget(runTarget),
          ...toRequestOptions({ requestId, timeoutMs }),
        }),
      );
    },
    update: async (scheduleId, { requestId, timeoutMs, newAgentConfig, ...patch }) => {
      if (patch.cadence) requireCron(patch.cadence);
      return returnedSchedule(
        await client.scheduleUpdate({
          ...patch,
          ...(newAgentConfig ? { newAgentConfig: toDaemonNewAgentPatch(newAgentConfig) } : {}),
          ...target(scheduleId, { requestId, timeoutMs }),
        }),
      );
    },
    pause: async (scheduleId, options) =>
      returnedSchedule(await client.schedulePause(target(scheduleId, options))),
    resume: async (scheduleId, options) =>
      returnedSchedule(await client.scheduleResume(target(scheduleId, options))),
    delete: async (scheduleId, options) => {
      accepted(await client.scheduleDelete(target(scheduleId, options)));
    },
    runOnce: async (scheduleId, options) =>
      returnedSchedule(
        await client.scheduleRunOnce({
          ...target(scheduleId, options),
          // The host answers when the run ends, which can take far longer than other requests.
          timeout: options?.timeoutMs ?? 0,
        }),
      ),
  };
}

// COMPAT(scheduleEveryMs): the host still runs `every` until 2027-01-17, so the type alone
// does not stop a JavaScript caller from writing one.
function requireCron(cadence: CronCadence): void {
  if (cadence.type !== "cron") throw new Error('Schedules take a cadence of type "cron"');
}

function toDaemonTarget(target: BySpaceScheduleTarget): CreateScheduleOptions["target"] {
  if (target.type === "agent") return target;
  const { provider: selection, options, ...config } = target.config;
  return {
    type: "new-agent",
    config: {
      ...config,
      ...parseProviderModel(selection),
      ...(options !== undefined ? { providerOptions: options } : {}),
    },
  };
}

function toDaemonNewAgentPatch({
  provider: selection,
  ...patch
}: NewAgentConfigPatch): UpdateScheduleOptions["newAgentConfig"] {
  return selection === undefined ? patch : { ...patch, ...parseProviderModel(selection) };
}

function accepted<T extends { error: string | null }>(payload: T): T {
  if (payload.error) throw new Error(payload.error);
  return payload;
}

function returnedSchedule<T>(payload: { schedule: T | null; error: string | null }): T {
  const { schedule } = accepted(payload);
  if (!schedule) throw new Error("The host did not return the schedule");
  return schedule;
}
