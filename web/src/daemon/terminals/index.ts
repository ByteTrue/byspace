import { z } from "zod";
import type { DaemonConnection } from "../daemon-connection.js";

const TerminalSchema = z.object({
  id: z.string(),
  workspaceId: z.string(),
  cwd: z.string(),
  name: z.string(),
});

export type BySpaceTerminal = z.infer<typeof TerminalSchema>;

export interface BySpaceTerminalCreateOptions {
  workspaceId: string;
  /** Process working directory; defaults to the workspace directory. */
  cwd?: string;
  name?: string;
  command?: string;
  args?: string[];
  size?: { rows: number; cols: number };
  requestId?: string;
}

export interface BySpaceTerminalListOptions {
  /** Ownership filter. When supplied, cwd does not restrict the results. */
  workspaceId?: string;
  /** Workspace root directory filter for unscoped listings. */
  cwd?: string;
  requestId?: string;
}

export interface BySpaceTerminalListResult {
  entries: BySpaceTerminal[];
  requestId: string;
}

export interface BySpaceTerminalCaptureOptions {
  start?: number;
  end?: number;
  stripAnsi?: boolean;
  requestId?: string;
}

export type BySpaceTerminalCaptureResult = Awaited<ReturnType<DaemonConnection["captureTerminal"]>>;

export interface BySpaceTerminalHandle {
  readonly id: string;
  current(): BySpaceTerminal | null;
  refresh(options?: { requestId?: string }): Promise<BySpaceTerminal | null>;
  /** Sends literal input and returns its UTF-16 length. Does not await command execution. */
  write(data: string): number;
  /** Expands CLI key tokens; other strings are literal. Returns the input's UTF-16 length. */
  sendKeys(keys: readonly string[]): number;
  capture(options?: BySpaceTerminalCaptureOptions): Promise<BySpaceTerminalCaptureResult>;
  kill(requestId?: string): Promise<void>;
}

export interface BySpaceTerminalActions {
  create(options: BySpaceTerminalCreateOptions): Promise<BySpaceTerminalHandle>;
  list(options?: BySpaceTerminalListOptions): Promise<BySpaceTerminalListResult>;
  ref(terminal: string | BySpaceTerminal): BySpaceTerminalHandle;
}

export interface BySpaceWorkspaceTerminalActions {
  create(
    options?: Omit<BySpaceTerminalCreateOptions, "workspaceId">,
  ): Promise<BySpaceTerminalHandle>;
  list(options?: { requestId?: string }): Promise<BySpaceTerminalListResult>;
}

type TerminalConnection = Pick<
  DaemonConnection,
  | "ensureConnected"
  | "getLastServerInfoMessage"
  | "createTerminal"
  | "listTerminals"
  | "sendTerminalInput"
  | "captureTerminal"
  | "killTerminal"
>;

/** @package */
export function createTerminalActions(
  daemonConnection: TerminalConnection,
  resolveWorkspaceDirectory: (workspaceId: string) => Promise<string>,
): BySpaceTerminalActions {
  function connection(): TerminalConnection {
    daemonConnection.ensureConnected();
    return daemonConnection;
  }

  const list = async (
    options: BySpaceTerminalListOptions = {},
  ): Promise<BySpaceTerminalListResult> => {
    const result = await connection().listTerminals(options.cwd, options.requestId, {
      workspaceId: options.workspaceId,
    });
    return {
      entries: result.terminals.map((terminal) => TerminalSchema.parse(terminal)),
      requestId: result.requestId,
    };
  };

  const ref = (terminal: string | BySpaceTerminal): BySpaceTerminalHandle => {
    const id = typeof terminal === "string" ? terminal : terminal.id;
    let current = typeof terminal === "string" ? null : terminal;
    const write = (data: string): number => {
      connection().sendTerminalInput(id, { type: "input", data });
      return data.length;
    };
    return {
      id,
      current: () => current,
      refresh: async (options) => {
        const result = await list(options);
        current = result.entries.find((entry) => entry.id === id) ?? null;
        return current;
      },
      write,
      sendKeys: (keys) => write(keys.map(resolveKeyToken).join("")),
      capture: (options = {}) => {
        const { requestId, ...captureOptions } = options;
        return connection().captureTerminal(id, captureOptions, requestId);
      },
      kill: async (requestId) => {
        const result = await connection().killTerminal(id, requestId);
        if (!result.success) throw new Error(`Failed to kill terminal ${id}`);
        current = null;
      },
    };
  };

  return {
    create: async ({ workspaceId, cwd, name, requestId, ...options }) => {
      const driver = connection();
      if (!workspaceId) throw new Error("workspaceId is required");
      const directory = cwd ?? (await resolveWorkspaceDirectory(workspaceId));
      const result = await driver.createTerminal(directory, name, requestId, {
        ...options,
        workspaceId,
      });
      if (result.error || !result.terminal) {
        throw new Error(result.error ?? "The daemon did not create a terminal");
      }
      return ref(TerminalSchema.parse(result.terminal));
    },
    list,
    ref,
  };
}

function resolveKeyToken(key: string): string {
  switch (key) {
    case "Enter":
      return "\r";
    case "Tab":
      return "\t";
    case "Escape":
      return "\u001b";
    case "Space":
      return " ";
    case "BSpace":
      return "\u007f";
    case "C-c":
      return "\u0003";
    case "C-d":
      return "\u0004";
    case "C-z":
      return "\u001a";
    case "C-l":
      return "\u000c";
    case "C-a":
      return "\u0001";
    case "C-e":
      return "\u0005";
    default:
      return key;
  }
}
