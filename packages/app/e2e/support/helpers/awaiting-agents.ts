import { type MockAgentWorkspace } from "./mock-agent";

const HOLD_WORKER_MS = 120_000;

export interface AwaitedWorker {
  agentId: string;
  workspaceId: string;
  /** Ends the worker's turn, which is how it reports back to the lead. */
  finish(): Promise<void>;
}

export interface LeadAwaitingWorkers {
  lead: MockAgentWorkspace;
  workers: AwaitedWorker[];
  cleanup(): Promise<void>;
}
