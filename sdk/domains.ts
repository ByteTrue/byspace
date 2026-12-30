import type {
  ScheduleCreateNewAgentConfig,
  ScheduleCreateRequest,
  ScheduleCreateTargetAgent,
  ScheduleCreateResponsePayload,
  ScheduleDeleteResponsePayload,
  ScheduleInspectResponsePayload,
  ScheduleListResponsePayload,
  ScheduleLogsResponsePayload,
  SchedulePauseResponsePayload,
  ScheduleResumeResponsePayload,
  ScheduleRunOnceResponsePayload,
  ScheduleUpdateRequest,
  ScheduleUpdateResponsePayload,
} from "../web/src/protocol/generated/domains/schedule-rpc.gen.js";
import type {
  CaptureTerminalRequest,
  CaptureTerminalResponsePayload,
  KillTerminalResponsePayload,
  SubscribeTerminalResponse,
  TerminalAppMessageResize,
  TerminalListResponsePayload,
} from "../web/src/protocol/generated/domains/terminal-messages.gen.js";
import type {
  ArchiveImpact,
  FetchWorkspacesRequestMessage,
  FetchWorkspacesResponseMessagePayload,
  OpenProjectResponseMessagePayload,
  ProjectAddResponsePayload,
  ProjectListResponseMessagePayload,
  WorkspaceArchiveResult,
  WorkspaceCreateRequest,
  WorkspaceCreateResponsePayload,
  WorkspaceLabelAssignmentSetRequest,
  WorkspaceLabelAssignmentSetResponsePayload,
  WorkspaceRecoveryRestoreRequest,
  WorkspaceRecoveryState,
  WorkspaceScriptOperationPayload,
  WorkspaceScriptStartResponseMessagePayload,
} from "../web/src/protocol/generated/domains/workspace-messages.gen.js";

export interface WorkspaceClient {
  addProject(cwd: string, requestId?: string): Promise<ProjectAddResponsePayload>;
  listProjects(requestId?: string): Promise<ProjectListResponseMessagePayload>;
  openProject(cwd: string, requestId?: string): Promise<OpenProjectResponseMessagePayload>;
  createWorkspace(
    input: Pick<WorkspaceCreateRequest, "source">,
    requestId?: string,
  ): Promise<WorkspaceCreateResponsePayload>;
  fetchWorkspaces(
    options?: Pick<FetchWorkspacesRequestMessage, "filter" | "sort" | "page"> & {
      requestId?: string;
    },
  ): Promise<FetchWorkspacesResponseMessagePayload>;
  setWorkspaceLabel(
    input: Omit<WorkspaceLabelAssignmentSetRequest, "type" | "requestId"> & { requestId?: string },
  ): Promise<WorkspaceLabelAssignmentSetResponsePayload>;
  listWorkspaceScripts(
    workspaceId: string,
    requestId?: string,
  ): Promise<WorkspaceScriptOperationPayload>;
  startWorkspaceScript(
    workspaceId: string,
    scriptName: string,
    requestId?: string,
  ): Promise<WorkspaceScriptStartResponseMessagePayload>;
  stopWorkspaceScript(
    workspaceId: string,
    scriptName: string,
    requestId?: string,
  ): Promise<WorkspaceScriptOperationPayload>;
  previewWorkspaceArchive(workspaceId: string): Promise<ArchiveImpact>;
  archiveWorkspace(
    workspaceId: string,
    review: string,
    requestId?: string,
  ): Promise<WorkspaceArchiveResult>;
  inspectWorkspaceRecovery(
    workspaceId: string,
    requestId?: string,
  ): Promise<WorkspaceRecoveryState>;
  restoreWorkspace(
    input: Omit<WorkspaceRecoveryRestoreRequest, "type" | "requestId"> & { requestId?: string },
  ): Promise<void>;
}

export interface TerminalClient {
  list(
    input: { cwd: string; workspaceId: string },
    requestId?: string,
  ): Promise<TerminalListResponsePayload>;
  /** Attach to the server session with this ID. A UI tab key alone does not identify one. */
  attach(terminalId: string, requestId?: string): Promise<SubscribeTerminalResponse["payload"]>;
  detach(terminalId: string): void;
  onOutput(terminalId: string, listener: (bytes: Uint8Array) => void): () => void;
  onExit(terminalId: string, listener: () => void): () => void;
  resize(
    terminalId: string,
    size: Pick<TerminalAppMessageResize, "rows" | "cols" | "intent">,
  ): void;
  capture(
    terminalId: string,
    range?: Pick<CaptureTerminalRequest, "start" | "end" | "stripAnsi">,
    requestId?: string,
  ): Promise<CaptureTerminalResponsePayload>;
  close(terminalId: string, requestId?: string): Promise<KillTerminalResponsePayload>;
}

export interface ScheduleClient {
  scheduleCreate(
    input: Omit<ScheduleCreateRequest, "type" | "requestId" | "cadence" | "target"> & {
      cadence: Extract<ScheduleCreateRequest["cadence"], { type: "cron" }>;
      target:
        | ScheduleCreateTargetAgent
        | {
            type: "new-agent";
            config: Omit<ScheduleCreateNewAgentConfig, "mcpServers" | "featureValues">;
          };
      requestId?: string;
    },
  ): Promise<ScheduleCreateResponsePayload>;
  scheduleList(requestId?: string): Promise<ScheduleListResponsePayload>;
  scheduleInspect(input: ScheduleSelector): Promise<ScheduleInspectResponsePayload>;
  scheduleLogs(input: ScheduleSelector): Promise<ScheduleLogsResponsePayload>;
  schedulePause(input: ScheduleSelector): Promise<SchedulePauseResponsePayload>;
  scheduleResume(input: ScheduleSelector): Promise<ScheduleResumeResponsePayload>;
  scheduleDelete(input: ScheduleSelector): Promise<ScheduleDeleteResponsePayload>;
  scheduleRunOnce(input: ScheduleSelector): Promise<ScheduleRunOnceResponsePayload>;
  scheduleUpdate(
    input: Omit<ScheduleUpdateRequest, "type" | "requestId" | "scheduleId" | "cadence"> &
      ScheduleSelector & {
        cadence?: Extract<ScheduleUpdateRequest["cadence"], { type: "cron" }>;
      },
  ): Promise<ScheduleUpdateResponsePayload>;
}

interface ScheduleSelector {
  id: string;
  requestId?: string;
}
