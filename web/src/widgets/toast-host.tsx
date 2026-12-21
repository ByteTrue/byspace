import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { CircleCheck, Info, TriangleAlert, X } from "lucide-react";
import { useToast } from "@/contexts/toast-api-context";
import { Alert } from "@/ui/alert";
import { Button } from "@/ui/button";
import {
  HEADER_INNER_HEIGHT,
  HEADER_INNER_HEIGHT_MOBILE,
  HEADER_TOP_PADDING_MOBILE,
} from "@/constants/layout";

export type ToastVariant = "default" | "info" | "success" | "warning" | "error";
export type ToastDismissReason = "dismissed" | "replaced";

export interface ToastShowOptions {
  icon?: ReactNode;
  variant?: ToastVariant;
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

interface ToastState {
  token: number;
  id: string;
  content: ReactNode;
  options: ToastShowOptions;
  durationMs: number | null;
}

interface ToastHost {
  api: ToastApi;
  toast: ToastState | null;
  dismiss: (token: number) => void;
}

interface ToastPositionStyle extends CSSProperties {
  "--toast-top": string;
  "--toast-mobile-top": string;
}

const TOAST_POSITION: ToastPositionStyle = {
  "--toast-top": `${HEADER_INNER_HEIGHT * 2 + 8}px`,
  "--toast-mobile-top": `calc(env(safe-area-inset-top) + ${HEADER_TOP_PADDING_MOBILE + HEADER_INNER_HEIGHT_MOBILE + 8}px)`,
};

const DEFAULT_DURATION_MS = 2200;
const VARIANT_ICONS = {
  default: null,
  info: <Info className="size-4" />,
  success: <CircleCheck className="size-4" />,
  warning: <TriangleAlert className="size-4" />,
  error: <TriangleAlert className="size-4" />,
};

export function useToastHost(): ToastHost {
  const { t } = useTranslation();
  const [toast, setToast] = useState<ToastState | null>(null);
  const current = useRef<ToastState | null>(null);
  const nextToken = useRef(0);
  const idleCallbacks = useRef<Array<() => void>>([]);
  const flushingIdle = useRef(false);

  const flushIdle = useCallback(() => {
    if (flushingIdle.current) return;
    flushingIdle.current = true;
    try {
      while (current.current === null && idleCallbacks.current.length > 0) {
        idleCallbacks.current.shift()!();
      }
    } finally {
      flushingIdle.current = false;
    }
  }, []);

  const whenIdle = useCallback(
    (callback: () => void) => {
      idleCallbacks.current.push(callback);
      flushIdle();
    },
    [flushIdle],
  );

  const dismiss = useCallback(
    (token: number) => {
      if (current.current?.token !== token) return;
      const previous = current.current;
      current.current = null;
      setToast(null);
      previous.options.onDismiss?.("dismissed");
      flushIdle();
    },
    [flushIdle],
  );

  const show = useCallback((content: ReactNode, options: ToastShowOptions = {}) => {
    if (!content || (typeof content === "string" && content.trim() === "")) return;
    const previous = current.current;
    const inPlace =
      options.updateKey !== undefined && previous?.options.updateKey === options.updateKey;
    if (inPlace && previous !== null) {
      const next: ToastState = {
        ...previous,
        content,
        options: { ...options, onDismiss: options.onDismiss ?? previous.options.onDismiss },
      };
      current.current = next;
      setToast(next);
      return;
    }
    const token = ++nextToken.current;
    const next: ToastState = {
      token,
      id: options.id ?? `toast-${token}`,
      content,
      options,
      durationMs: options.durationMs === undefined ? DEFAULT_DURATION_MS : options.durationMs,
    };
    current.current = next;
    setToast(next);
    previous?.options.onDismiss?.("replaced");
  }, []);

  const api = useMemo<ToastApi>(
    () => ({
      show,
      whenIdle,
      copied: (label?: string) =>
        show(label ? t("common.states.copiedLabel", { label }) : t("common.states.copied"), {
          variant: "success",
        }),
      error: (message: string) => show(message, { variant: "error", durationMs: 3200 }),
      dismiss: (id: string) => {
        if (current.current?.id === id) dismiss(current.current.token);
      },
    }),
    [dismiss, show, t, whenIdle],
  );

  return { api, toast, dismiss };
}

/** Existing panel callers share the provider's host instead of a global toast singleton. */
export function useToastApi(): ToastApi {
  return useToast();
}

/** Each mounted provider owns one visible toast, below the workspace header and tabs. */
export function AppToaster({ host }: { host: ToastHost }) {
  const { t } = useTranslation();
  const { toast, dismiss } = host;
  const token = toast?.token;
  const durationMs = toast?.durationMs ?? null;
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const deadline = useRef<number | null>(null);
  const remaining = useRef(0);
  const hovered = useRef(false);

  const clearTimer = useCallback(() => {
    if (timer.current !== null) clearTimeout(timer.current);
    timer.current = null;
    deadline.current = null;
  }, []);

  const startTimer = useCallback(() => {
    clearTimer();
    if (token === undefined || durationMs === null || hovered.current) return;
    deadline.current = Date.now() + remaining.current;
    timer.current = setTimeout(() => dismiss(token), remaining.current);
  }, [clearTimer, dismiss, durationMs, token]);

  useEffect(() => {
    if (token === undefined) hovered.current = false;
    remaining.current = Math.max(0, durationMs ?? 0);
    startTimer();
    return clearTimer;
  }, [clearTimer, durationMs, startTimer, token]);

  const pause = useCallback(() => {
    hovered.current = true;
    if (deadline.current !== null) remaining.current = Math.max(0, deadline.current - Date.now());
    clearTimer();
  }, [clearTimer]);

  const resume = useCallback(() => {
    hovered.current = false;
    startTimer();
  }, [startTimer]);

  const close = useCallback(() => {
    if (token !== undefined) dismiss(token);
  }, [dismiss, token]);

  if (toast === null) return null;
  const variant = toast.options.variant ?? "default";
  const icon = toast.options.icon ?? VARIANT_ICONS[variant];
  const alertVariant = variant === "error" ? "destructive" : "default";

  return createPortal(
    <div
      className="pointer-events-none fixed inset-x-4 z-[100] flex justify-center top-[var(--toast-mobile-top)] md:top-[var(--toast-top)]"
      style={TOAST_POSITION}
    >
      <Alert
        variant={alertVariant}
        className="pointer-events-auto w-fit max-w-[480px] pr-10 shadow-md"
        onPointerEnter={pause}
        onPointerLeave={resume}
      >
        {icon}
        <div
          className="min-w-0 break-words"
          data-testid={toast.options.testID ?? "app-toast-message"}
        >
          {toast.content}
        </div>
        <Button
          variant="ghost"
          size="icon-xs"
          className="absolute top-1.5 right-1.5"
          aria-label={t("common.actions.close")}
          onClick={close}
        >
          <X />
        </Button>
      </Alert>
    </div>,
    document.body,
  );
}
