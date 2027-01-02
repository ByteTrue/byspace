import { type MockAgentWorkspace } from "./mock-agent";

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
