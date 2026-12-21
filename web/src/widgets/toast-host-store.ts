import type { ReactNode } from "react";

export type ToastVariant = "default" | "info" | "success" | "warning" | "error";
export type ToastDismissReason = "dismissed" | "replaced";

export interface ToastShowOptions {
  icon?: ReactNode;
  variant?: ToastVariant;
  /** Fit a short, persistent status to its icon and label. */
  compact?: boolean;
  /** null keeps it until dismissed. */
  durationMs?: number | null;
  testID?: string;
  /** Reusing an ID replaces the status and starts its new duration. */
  id?: string;
  /** A matching key updates content/actions, preserving the ID, deadline and dismissal callback
   * (unless a new callback is supplied). Unlike status IDs, this never restarts the timer. */
  updateKey?: object;
  /** Runs once on timeout/manual dismissal, or replacement by another toast. */
  onDismiss?: (reason: ToastDismissReason) => void;
}

export interface ToastApi {
  show: (content: ReactNode, options?: ToastShowOptions) => void;
  copied: (label?: string) => void;
  error: (message: string) => void;
  dismiss: (id: string) => void;
  /** Runs when this host has no toast. FIFO callbacks stop if an earlier callback shows one. */
  whenIdle: (callback: () => void) => void;
}

export interface ToastState {
  token: number;
  id: string;
  content: ReactNode;
  options: ToastShowOptions;
  durationMs: number | null;
}

const DEFAULT_DURATION_MS = 2200;

/** One synchronous owner per host, including reentrant dismissal and idle callbacks. */
export function createToastHostStore() {
  let toast: ToastState | null = null;
  let nextToken = 0;
  let active = true;
  let flushingIdle = false;
  const idleCallbacks: Array<() => void> = [];
  const listeners = new Set<() => void>();

  function publish(next: ToastState | null) {
    toast = next;
    for (const listener of listeners) listener();
  }

  function flushIdle() {
    if (flushingIdle) return;
    flushingIdle = true;
    try {
      while (idleCallbacks.length > 0) {
        if (!active || toast !== null) break;
        idleCallbacks.shift()!();
      }
    } finally {
      flushingIdle = false;
    }
  }

  function dismiss(token: number) {
    if (!active || toast?.token !== token) return;
    const previous = toast;
    publish(null);
    previous.options.onDismiss?.("dismissed");
    flushIdle();
  }

  return {
    getSnapshot: () => toast,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    mount() {
      active = true;
    },
    unmount() {
      active = false;
      toast = null;
      idleCallbacks.length = 0;
    },
    dismiss,
    dismissId(id: string) {
      if (toast?.id === id) dismiss(toast.token);
    },
    whenIdle(callback: () => void) {
      if (!active) return;
      idleCallbacks.push(callback);
      flushIdle();
    },
    show(content: ReactNode, options: ToastShowOptions = {}) {
      if (!active || !content || (typeof content === "string" && content.trim() === "")) return;
      const previous = toast;
      const inPlace =
        options.updateKey !== undefined && previous?.options.updateKey === options.updateKey;
      if (inPlace && previous !== null) {
        publish({
          ...previous,
          content,
          options: { ...options, onDismiss: options.onDismiss ?? previous.options.onDismiss },
        });
        return;
      }
      const token = ++nextToken;
      publish({
        token,
        id: options.id ?? `toast-${token}`,
        content,
        options,
        durationMs: options.durationMs === undefined ? DEFAULT_DURATION_MS : options.durationMs,
      });
      previous?.options.onDismiss?.("replaced");
    },
  };
}
