import {
  useCallback,
  useMemo,
  useReducer,
  useState,
  useSyncExternalStore,
  type ChangeEvent,
  type KeyboardEvent,
} from "react";
import { useLocation } from "react-router";
import { useTranslation } from "react-i18next";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { Alert, AlertDescription, AlertTitle } from "@/ui/alert";
import { Button } from "@/ui/button";
import { Field, FieldLabel } from "@/ui/field";
import { Input } from "@/ui/input";
import {
  getHostRuntimeStore,
  useHostMutations,
  useHosts,
  type HostRuntimeSnapshot,
} from "@/runtime/host-runtime";
import type { HostProfile } from "@/types/host-connection";
import type { DaemonHelloRejection } from "@/daemon/daemon-connection";
import { resolveHostRefusal } from "./host-refusal";

function serverIdFromPath(pathname: string): string | null {
  const patterns = [
    /^\/settings\/device-hosts\/([^/]+)/,
    /^\/settings\/hosts\/([^/]+)/,
    /^\/h\/([^/]+)/,
  ];
  for (const pattern of patterns) {
    const match = pattern.exec(pathname);
    if (match?.[1]) return decodeURIComponent(match[1]);
  }
  return null;
}

interface RejectedHostEntry {
  host: HostProfile;
  rejection: DaemonHelloRejection;
  snapshot: HostRuntimeSnapshot;
}

function useRejectedHosts(hosts: HostProfile[]): RejectedHostEntry[] {
  const store = getHostRuntimeStore();
  useSyncExternalStore(
    (onStoreChange) => store.subscribeAll(onStoreChange),
    () => store.getVersion(),
    () => store.getVersion(),
  );
  const result: RejectedHostEntry[] = [];
  for (const host of hosts) {
    const snapshot = store.getSnapshot(host.serverId);
    if (snapshot?.helloRejection) {
      result.push({ host, rejection: snapshot.helloRejection, snapshot });
    }
  }
  return result;
}

export function HostRefusalSheetHost() {
  const hosts = useHosts();
  const location = useLocation();
  const rejected = useRejectedHosts(hosts);
  const [dismissed, setDismissed] = useState<Set<string>>(() => new Set());
  const routeServerId = serverIdFromPath(location.pathname);
  const active = useMemo(() => {
    const visible = rejected.filter((entry) => {
      const key = `${entry.host.serverId}:${entry.rejection.reason}:${entry.rejection.message ?? ""}`;
      return !dismissed.has(key);
    });
    const routeMatch = routeServerId
      ? visible.find((entry) => entry.host.serverId === routeServerId)
      : undefined;
    return routeMatch ?? visible[0] ?? null;
  }, [dismissed, rejected, routeServerId]);

  const activeKey = active
    ? `${active.host.serverId}:${active.rejection.reason}:${active.rejection.message ?? ""}`
    : null;
  const activeServerId = active?.host.serverId ?? null;
  const handleDismiss = useCallback(() => {
    if (!activeKey) return;
    setDismissed((prev) => new Set(prev).add(activeKey));
  }, [activeKey]);
  const handleRetry = useCallback(async () => {
    if (!activeKey || !activeServerId) return;
    setDismissed((prev) => {
      const next = new Set(prev);
      next.delete(activeKey);
      return next;
    });
    await getHostRuntimeStore().retryHostConnection(activeServerId);
  }, [activeKey, activeServerId]);

  if (!active || !activeKey) return null;
  return (
    <HostRefusalSheet
      key={activeKey}
      serverId={active.host.serverId}
      hostName={active.host.label.trim() || active.host.serverId}
      rejection={active.rejection}
      onDismiss={handleDismiss}
      onRetry={handleRetry}
    />
  );
}

interface RefusalFormState {
  password: string;
  showPassword: boolean;
  submitting: boolean;
  error: string | null;
  passwordRequested: boolean;
}

type RefusalFormAction =
  | { type: "set_password"; value: string }
  | { type: "toggle_show_password" }
  | { type: "request_password" }
  | { type: "submit_started" }
  | { type: "submit_finished"; error: string | null }
  | { type: "set_error"; error: string | null };

const INITIAL_REFUSAL_FORM: RefusalFormState = {
  password: "",
  showPassword: false,
  submitting: false,
  error: null,
  passwordRequested: false,
};

function refusalFormReducer(state: RefusalFormState, action: RefusalFormAction): RefusalFormState {
  switch (action.type) {
    case "set_password":
      return { ...state, password: action.value, error: null };
    case "toggle_show_password":
      return { ...state, showPassword: !state.showPassword };
    case "request_password":
      return { ...state, passwordRequested: true };
    case "submit_started":
      return { ...state, submitting: true, error: null };
    case "submit_finished":
      return { ...state, submitting: false, error: action.error };
    case "set_error":
      return { ...state, error: action.error };
  }
}

function HostRefusalSheet({
  serverId,
  hostName,
  rejection,
  onDismiss,
  onRetry,
}: {
  serverId: string;
  hostName: string;
  rejection: DaemonHelloRejection;
  onDismiss: () => void;
  onRetry: () => Promise<void>;
}) {
  const { t } = useTranslation();
  const { submitHostPassword } = useHostMutations();
  const [form, dispatch] = useReducer(refusalFormReducer, INITIAL_REFUSAL_FORM);

  const presentation = useMemo(
    () =>
      resolveHostRefusal({
        rejection,
        hostName,
        t,
        passwordRequested: form.passwordRequested,
      }),
    [form.passwordRequested, hostName, rejection, t],
  );
  const showPasswordForm = presentation.canEnterPassword;

  const handleSubmit = useCallback(async () => {
    if (form.submitting) return;
    const trimmed = form.password.trim();
    if (!trimmed) {
      dispatch({ type: "set_error", error: t("hostRefusal.passwordSheet.requiredError") });
      return;
    }
    dispatch({ type: "submit_started" });
    let error: string | null = null;
    try {
      const result = await submitHostPassword(serverId, trimmed);
      if (result.status === "online") {
        onDismiss();
        return;
      }
      if (result.status === "rejected") {
        if (result.rejection.reason === "incorrect_password") {
          error = t("hostRefusal.passwordSheet.incorrectError");
        } else {
          const next = resolveHostRefusal({ rejection: result.rejection, hostName, t });
          error =
            next.hostMessage ??
            next.description ??
            t("hostRefusal.refusedByHost.description", { hostName });
        }
      } else if (result.code === "host_not_found") {
        error = t("settings.host.notFound");
      } else {
        error = result.message || t("hostRefusal.refusedByHost.description", { hostName });
      }
    } finally {
      dispatch({ type: "submit_finished", error });
    }
  }, [form.password, form.submitting, hostName, onDismiss, serverId, submitHostPassword, t]);

  const handlePress = useCallback(() => {
    if (!showPasswordForm) {
      void onRetry();
      return;
    }
    void handleSubmit();
  }, [handleSubmit, onRetry, showPasswordForm]);

  const handlePasswordChange = useCallback((event: ChangeEvent<HTMLInputElement>) => {
    dispatch({ type: "set_password", value: event.target.value });
  }, []);
  const handlePasswordKeyDown = useCallback(
    (event: KeyboardEvent<HTMLInputElement>) => {
      if (event.key === "Enter" && !event.nativeEvent.isComposing) {
        void handleSubmit();
      }
    },
    [handleSubmit],
  );
  const toggleShowPassword = useCallback(() => dispatch({ type: "toggle_show_password" }), []);
  const choosePassword = useCallback(() => dispatch({ type: "request_password" }), []);

  let primaryLabel = t("common.actions.retry");
  if (showPasswordForm) {
    primaryLabel = form.submitting
      ? t("hostRefusal.passwordSheet.connecting")
      : t("hostRefusal.passwordSheet.connect");
  }
  const shownError =
    form.error ??
    (rejection.reason === "incorrect_password"
      ? t("hostRefusal.passwordSheet.incorrectError")
      : null);

  const header = useMemo<SheetHeader>(
    () => ({ title: presentation.title, subtitle: hostName }),
    [hostName, presentation.title],
  );

  return (
    <AdaptiveModalSheet
      header={header}
      visible
      onClose={onDismiss}
      desktopMaxWidth={440}
      testID="host-refusal-sheet"
    >
      <div className="flex flex-col gap-4">
        {presentation.description ? (
          <Alert>
            <AlertTitle>{presentation.title}</AlertTitle>
            <AlertDescription>{presentation.description}</AlertDescription>
          </Alert>
        ) : null}
        {presentation.hostMessage ? (
          <Alert>
            <AlertDescription>{presentation.hostMessage}</AlertDescription>
          </Alert>
        ) : null}
        {showPasswordForm ? (
          <>
            <Field>
              <FieldLabel>{t("hostRefusal.passwordSheet.label")}</FieldLabel>
              <div className="flex flex-row items-center gap-2">
                <Input
                  type={form.showPassword ? "text" : "password"}
                  value={form.password}
                  placeholder={t("hostRefusal.passwordSheet.placeholder")}
                  autoFocus
                  autoCapitalize="none"
                  autoCorrect="off"
                  onChange={handlePasswordChange}
                  onKeyDown={handlePasswordKeyDown}
                  data-testid="host-refusal-password-input"
                />
                <Button variant="ghost" size="sm" type="button" onClick={toggleShowPassword}>
                  {form.showPassword
                    ? t("pairing.direct.passwordVisibility.hide")
                    : t("pairing.direct.passwordVisibility.show")}
                </Button>
              </div>
            </Field>
            {shownError ? (
              <Alert variant="destructive" data-testid="host-refusal-error">
                <AlertDescription>{shownError}</AlertDescription>
              </Alert>
            ) : null}
          </>
        ) : null}
        {!showPasswordForm && presentation.canEnterPassword ? (
          <Button variant="outline" onClick={choosePassword} disabled={form.submitting}>
            {t("hostRefusal.actions.enterPassword")}
          </Button>
        ) : null}
        <div className="flex flex-row justify-end gap-2">
          <Button variant="secondary" onClick={onDismiss} disabled={form.submitting}>
            {t("common.actions.cancel")}
          </Button>
          <Button
            variant="default"
            onClick={handlePress}
            disabled={form.submitting}
            data-testid="host-refusal-primary"
          >
            {primaryLabel}
          </Button>
        </div>
      </div>
    </AdaptiveModalSheet>
  );
}
