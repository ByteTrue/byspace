import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useSyncExternalStore,
  useState,
  type CSSProperties,
} from "react";
import { createPortal } from "react-dom";
import { cn } from "cn";
import { useTranslation } from "react-i18next";
import { CircleCheck, Info, TriangleAlert, X } from "lucide-react";
import { createToastHostStore, type ToastApi, type ToastState } from "./toast-host-store";
export type {
  ToastApi,
  ToastVariant,
  ToastDismissReason,
  ToastShowOptions,
  ToastWhenIdleInput,
} from "./toast-host-store";
import { useToast } from "@/contexts/toast-api-context";
import { Alert } from "@/ui/alert";
import { Button } from "@/ui/button";
import {
  HEADER_INNER_HEIGHT,
  HEADER_INNER_HEIGHT_MOBILE,
  HEADER_TOP_PADDING_MOBILE,
} from "@/constants/layout";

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

const VARIANT_ICONS = {
  default: null,
  info: <Info className="size-4" />,
  success: <CircleCheck className="size-4" />,
  warning: <TriangleAlert className="size-4" />,
  error: <TriangleAlert className="size-4" />,
};

export function useToastHost(): ToastHost {
  const { t } = useTranslation();
  const [store] = useState(createToastHostStore);
  const toast = useSyncExternalStore(store.subscribe, store.getSnapshot, store.getSnapshot);
  useEffect(() => {
    store.mount();
    return store.unmount;
  }, [store]);

  const api = useMemo<ToastApi>(
    () => ({
      show: store.show,
      whenIdle: store.whenIdle,
      copied: (label?: string) =>
        store.show(label ? t("common.states.copiedLabel", { label }) : t("common.states.copied"), {
          variant: "success",
        }),
      error: (message: string) => store.show(message, { variant: "error", durationMs: 3200 }),
      dismiss: store.dismissId,
    }),
    [store, t],
  );

  return { api, toast, dismiss: store.dismiss };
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
        className={cn(
          "pointer-events-auto w-fit max-w-[480px] pr-10",
          toast.options.compact
            ? "bg-popover pl-3 font-medium text-popover-foreground shadow-sm"
            : "shadow-md",
        )}
        onPointerEnter={pause}
        onPointerLeave={resume}
      >
        <div
          className="flex min-w-0 items-center gap-2"
          data-testid={toast.options.testID ?? "app-toast-message"}
        >
          {icon ? <span className="shrink-0 [&>svg]:size-4">{icon}</span> : null}
          <div className="min-w-0 break-words">{toast.content}</div>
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
