import { useCallback, useEffect, useMemo, useState, useSyncExternalStore } from "react";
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

function useRejectedHosts(hosts: HostProfile[]): Array<{
  host: HostProfile;
  rejection: DaemonHelloRejection;
  snapshot: HostRuntimeSnapshot;
}> {
  const store = getHostRuntimeStore();
  useSyncExternalStore(
    (onStoreChange) => store.subscribeAll(onStoreChange),
    () => store.getVersion(),
    () => store.getVersion(),
  );
  const result: Array<{
    host: HostProfile;
    rejection: DaemonHelloRejection;
    snapshot: HostRuntimeSnapshot;
  }> = [];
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
      hostName={active.host.label?.trim() || active.host.serverId}
      rejection={active.rejection}
      onDismiss={handleDismiss}
      onRetry={handleRetry}
    />
  );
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
  const [password, setPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [passwordRequested, setPasswordRequested] = useState(false);

  const presentation = useMemo(
    () => resolveHostRefusal({ rejection, hostName, t, passwordRequested }),
    [hostName, passwordRequested, rejection, t],
  );
  const showPasswordForm = presentation.canEnterPassword;

  useEffect(() => {
    setError(null);
    setPasswordRequested(false);
  }, [rejection.reason, rejection.message]);

  const handleSubmit = useCallback(async () => {
    if (submitting) return;
    const trimmed = password.trim();
    if (!trimmed) {
      setError(t("hostRefusal.passwordSheet.requiredError"));
      return;
    }
    setSubmitting(true);
    setError(null);
    try {
      const result = await submitHostPassword(serverId, trimmed);
      if (result.status === "online") {
        onDismiss();
        return;
      }
      if (result.status === "rejected") {
        if (result.rejection?.reason === "incorrect_password") {
          setError(t("hostRefusal.passwordSheet.incorrectError"));
        } else if (result.rejection) {
          const next = resolveHostRefusal({ rejection: result.rejection, hostName, t });
          setError(
            next.hostMessage ??
              next.description ??
              t("hostRefusal.refusedByHost.description", { hostName }),
          );
        } else {
          setError(t("hostRefusal.refusedByHost.description", { hostName }));
        }
        return;
      }
      setError(result.message || t("hostRefusal.refusedByHost.description", { hostName }));
    } finally {
      setSubmitting(false);
    }
  }, [hostName, onDismiss, password, serverId, submitHostPassword, submitting, t]);

  const handlePress = useCallback(() => {
    if (!showPasswordForm) {
      void onRetry();
      return;
    }
    void handleSubmit();
  }, [handleSubmit, onRetry, showPasswordForm]);

  const handlePasswordInput = useCallback((event: React.ChangeEvent<HTMLInputElement>) => {
    setPassword(event.target.value);
    setError(null);
  }, []);
  const handlePasswordKeyDown = useCallback(
    (event: React.KeyboardEvent<HTMLInputElement>) => {
      if (event.key === "Enter" && !event.nativeEvent.isComposing) {
        void handleSubmit();
      }
    },
    [handleSubmit],
  );
  const toggleShowPassword = useCallback(() => setShowPassword((value) => !value), []);
  const choosePassword = useCallback(() => setPasswordRequested(true), []);
  let primaryLabel = t("common.actions.retry");
  if (showPasswordForm) {
    primaryLabel = submitting
      ? t("hostRefusal.passwordSheet.connecting")
      : t("hostRefusal.passwordSheet.connect");
  }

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
                  type={showPassword ? "text" : "password"}
                  value={password}
                  placeholder={t("hostRefusal.passwordSheet.placeholder")}
                  autoFocus
                  autoCapitalize="none"
                  autoCorrect="off"
                  onChange={handlePasswordInput}
                  onKeyDown={handlePasswordKeyDown}
                  data-testid="host-refusal-password-input"
                />
                <Button variant="ghost" size="sm" type="button" onClick={toggleShowPassword}>
                  {showPassword ? t("devices.password.hide") : t("devices.password.show")}
                </Button>
              </div>
            </Field>
            {error ? (
              <Alert variant="destructive" data-testid="host-refusal-error">
                <AlertDescription>{error}</AlertDescription>
              </Alert>
            ) : null}
          </>
        ) : null}
        {!showPasswordForm && presentation.canEnterPassword ? (
          <Button variant="outline" onClick={choosePassword} disabled={submitting}>
            {t("hostRefusal.actions.enterPassword")}
          </Button>
        ) : null}
        <div className="flex flex-row justify-end gap-2">
          <Button variant="secondary" onClick={onDismiss} disabled={submitting}>
            {t("common.actions.cancel")}
          </Button>
          <Button
            variant="default"
            onClick={handlePress}
            disabled={submitting}
            data-testid="host-refusal-primary"
          >
            {primaryLabel}
          </Button>
        </div>
      </div>
    </AdaptiveModalSheet>
  );
}
