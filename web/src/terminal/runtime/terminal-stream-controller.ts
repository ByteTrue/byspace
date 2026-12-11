import type { SubscribeTerminalRequest, TerminalState } from "@/protocol/messages";
import type { TerminalOutputData } from "./terminal-emulator-runtime";
import { i18n } from "@/i18n/i18next";
import { nativePerformanceTrace, traceInstant } from "@/performance/native-trace";

export interface TerminalStreamControllerConnection {
  subscribeTerminal: (
    terminalId: string,
    options?: { restore?: SubscribeTerminalRequest["restore"] },
  ) => Promise<{
    terminalId: string;
    error?: string | null;
  }>;
  unsubscribeTerminal: (terminalId: string) => void;
  sendTerminalInput: (
    terminalId: string,
    message: { type: "resize"; rows: number; cols: number; intent: "claim" | "update" },
  ) => void;
  onTerminalStreamEvent: (
    handler: (
      event:
        | { terminalId: string; type: "output"; data: Uint8Array }
        | { terminalId: string; type: "snapshot"; state: TerminalState }
        | { terminalId: string; type: "restore"; data: Uint8Array },
    ) => void,
  ) => () => void;
}

export interface TerminalStreamControllerSize {
  rows: number;
  cols: number;
}

export interface TerminalStreamControllerStatus {
  terminalId: string | null;
  isAttaching: boolean;
  error: string | null;
}

export interface TerminalStreamControllerOptions {
  connection: TerminalStreamControllerConnection;
  getPreferredSize: () => TerminalStreamControllerSize | null;
  onOutput: (input: { terminalId: string; data: TerminalOutputData }) => void;
  onSnapshot: (input: { terminalId: string; state: TerminalState }) => void;
  onRestore?: (input: { terminalId: string; data: TerminalOutputData }) => void;
  getRestoreOptions?: () => SubscribeTerminalRequest["restore"] | undefined;
  onStatusChange?: (status: TerminalStreamControllerStatus) => void;
}

const TERMINAL_EXITED_ERROR = "Terminal exited";

export class TerminalStreamController {
  private readonly unsubscribeStreamEvents: () => void;
  private terminalId: string | null = null;
  private rendererTerminalId: string | null = null;
  private disposed = false;

  constructor(private readonly options: TerminalStreamControllerOptions) {
    this.unsubscribeStreamEvents = this.options.connection.onTerminalStreamEvent((event) => {
      if (this.disposed) {
        return;
      }
      if (event.type === "snapshot") {
        if (event.terminalId !== this.terminalId) {
          return;
        }
        this.options.onSnapshot({ terminalId: event.terminalId, state: event.state });
        return;
      }
      if (event.type === "restore") {
        if (event.terminalId !== this.terminalId) {
          return;
        }
        if (event.data.length > 0) {
          this.options.onRestore?.({ terminalId: event.terminalId, data: event.data });
        }
        return;
      }
      if (
        event.terminalId === (this.terminalId ?? this.rendererTerminalId) &&
        event.data.length > 0
      ) {
        const traceEnabled = nativePerformanceTrace.isEnabled();
        if (traceEnabled) {
          traceInstant("byspace.terminal.stream-controller.output", {
            size: String(event.data.byteLength),
          });
        }
        this.options.onOutput({ terminalId: event.terminalId, data: event.data });
        if (traceEnabled) {
          traceInstant("byspace.terminal.stream-controller.on-output", {
            size: String(event.data.byteLength),
          });
        }
      }
    });
  }

  setTerminal(input: { terminalId: string | null }): void {
    if (this.disposed || input.terminalId === this.terminalId) {
      return;
    }
    const nextTerminalId = input.terminalId;
    const previousTerminalId = this.terminalId;
    this.terminalId = nextTerminalId;
    if (nextTerminalId) {
      this.rendererTerminalId = nextTerminalId;
    }
    if (previousTerminalId) {
      this.options.connection.unsubscribeTerminal(previousTerminalId);
    }
    if (!nextTerminalId) {
      this.options.onStatusChange?.({ terminalId: null, isAttaching: false, error: null });
      return;
    }
    const restore = this.options.getRestoreOptions?.();
    this.options.onStatusChange?.({ terminalId: nextTerminalId, isAttaching: true, error: null });
    void this.options.connection
      .subscribeTerminal(nextTerminalId, restore ? { restore } : undefined)
      .then((payload) => {
        if (this.disposed || this.terminalId !== nextTerminalId) {
          return;
        }
        if (payload.error) {
          this.terminalId = null;
          this.options.onStatusChange?.({
            terminalId: nextTerminalId,
            isAttaching: false,
            error: payload.error,
          });
          return;
        }
        const preferredSize = restore?.size ? null : this.options.getPreferredSize();
        if (preferredSize) {
          this.options.connection.sendTerminalInput(nextTerminalId, {
            type: "resize",
            rows: preferredSize.rows,
            cols: preferredSize.cols,
            intent: "claim",
          });
        }
        this.options.onStatusChange?.({
          terminalId: nextTerminalId,
          isAttaching: false,
          error: null,
        });
        return;
      })
      .catch((error: unknown) => {
        if (this.disposed || this.terminalId !== nextTerminalId) {
          return;
        }
        this.terminalId = null;
        this.options.onStatusChange?.({
          terminalId: nextTerminalId,
          isAttaching: false,
          error:
            error instanceof Error ? error.message : i18n.t("workspace.terminal.unableToSubscribe"),
        });
      });
  }

  handleTerminalExit(input: { terminalId: string }): void {
    if (this.disposed || input.terminalId !== this.terminalId) {
      return;
    }
    this.terminalId = null;
    this.rendererTerminalId = null;
    this.options.onStatusChange?.({
      terminalId: input.terminalId,
      isAttaching: false,
      error: TERMINAL_EXITED_ERROR,
    });
  }

  dispose(): void {
    if (this.disposed) {
      return;
    }
    this.disposed = true;
    const terminalId = this.terminalId;
    this.terminalId = null;
    this.rendererTerminalId = null;
    if (terminalId) {
      this.options.connection.unsubscribeTerminal(terminalId);
    }
    this.unsubscribeStreamEvents();
    this.options.onStatusChange?.({ terminalId: null, isAttaching: false, error: null });
  }
}
