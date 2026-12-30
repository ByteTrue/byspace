import type { TerminalClient } from "@/daemon/daemon-connection";
import type { SubscribeTerminalRequest, TerminalState } from "@/protocol/messages";
import type { TerminalOutputData } from "./terminal-emulator-runtime";
import { i18n } from "@/i18n/i18next";
import { DaemonRpcError } from "@/rpc/error";
import { nativePerformanceTrace, traceInstant } from "@/performance/native-trace";

export type TerminalStreamControllerConnection = Pick<
  TerminalClient,
  "subscribeTerminal" | "unsubscribeTerminal" | "sendTerminalInput" | "onTerminalStreamEvent"
>;

export interface TerminalStreamControllerSize {
  rows: number;
  cols: number;
}

export interface TerminalStreamControllerStatus {
  terminalId: string | null;
  isAttaching: boolean;
  error: string | null;
  denied?: boolean;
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
  private subscriptionGeneration = 0;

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
    const generation = ++this.subscriptionGeneration;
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
        if (
          this.disposed ||
          this.subscriptionGeneration !== generation ||
          this.terminalId !== nextTerminalId
        ) {
          return;
        }
        if (payload.terminalId !== nextTerminalId) {
          this.options.connection.unsubscribeTerminal(nextTerminalId);
          this.terminalId = null;
          this.options.onStatusChange?.({
            terminalId: nextTerminalId,
            isAttaching: false,
            error: i18n.t("workspace.terminal.unableToSubscribe"),
          });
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
        if (
          this.disposed ||
          this.subscriptionGeneration !== generation ||
          this.terminalId !== nextTerminalId
        ) {
          return;
        }
        this.terminalId = null;
        this.options.onStatusChange?.({
          terminalId: nextTerminalId,
          isAttaching: false,
          error:
            error instanceof Error ? error.message : i18n.t("workspace.terminal.unableToSubscribe"),
          ...(error instanceof DaemonRpcError && error.code === "access_denied"
            ? { denied: true }
            : {}),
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
