import type { normalizeWorkspaceDescriptor } from "@/stores/session-store";
import type { AgentAttachment } from "@/protocol/agent-attachments";
import type { WorkspaceTabTarget } from "@/workspace-tabs/model";

export interface CreatedTerminal {
  terminalId: string;
}

export interface CreateTerminalWorkspaceInput {
  cwd: string;
  prompt: string;
  ensureWorkspace: (input: {
    cwd: string;
    prompt: string;
    attachments: AgentAttachment[];
    withInitialAgent: boolean;
  }) => Promise<ReturnType<typeof normalizeWorkspaceDescriptor>>;
  createTerminal: (input: {
    workspaceDirectory: string;
    workspaceId: string;
  }) => Promise<CreatedTerminal>;
  /** Types text into a live terminal. Used for the shell path, where the typed command is a command, not argv. */
  sendTerminalInput: (terminalId: string, data: string) => void;
  serverId: string;
  navigate: (serverId: string, workspaceId: string, target: WorkspaceTabTarget) => void;
}

export async function runCreateTerminalWorkspace(
  input: CreateTerminalWorkspaceInput,
): Promise<void> {
  const { cwd, prompt, ensureWorkspace, createTerminal, sendTerminalInput, serverId, navigate } =
    input;
  const ensuredWorkspace = await ensureWorkspace({
    cwd,
    prompt,
    attachments: [],
    withInitialAgent: false,
  });
  const createdTerminal = await createTerminal({
    workspaceDirectory: ensuredWorkspace.workspaceDirectory,
    workspaceId: ensuredWorkspace.id,
  });

  // Let the user's shell parse quoting, pipes, and globs.
  const trimmedPrompt = prompt.trim();
  if (trimmedPrompt) {
    sendTerminalInput(createdTerminal.terminalId, `${trimmedPrompt}\r`);
  }

  navigate(serverId, ensuredWorkspace.id, {
    kind: "terminal",
    terminalId: createdTerminal.terminalId,
  });
}
