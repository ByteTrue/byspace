import {
  useCallback,
  useEffect,
  useMemo,
  useReducer,
  useSyncExternalStore,
  type ChangeEvent,
  type KeyboardEvent,
} from "react";
import { useTranslation } from "react-i18next";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { Alert, AlertDescription, AlertTitle } from "@/ui/alert";
import { Button } from "@/ui/button";
import { Field, FieldLabel } from "@/ui/field";
import { Input } from "@/ui/input";
import type { DaemonHelloRejection } from "@/daemon/daemon-connection";
import {
  getHostRuntimeStore,
  useHostMutations,
  useHostRuntimeSnapshot,
  useHosts,
  type HostRuntimeSnapshot,
} from "@/runtime/host-runtime";
import {
  getHostRefusalActionLabel,
  resolveHostRefusal,
  type HostRefusalAction,
  type HostRefusalPresentation,
} from "@/hosts/host-refusal";
import { HostRefusalFollowUps } from "@/hosts/host-refusal-body";
import { useHostRefusalAction } from "@/hosts/host-refusal-alert";
import {
  hostRefusalSheetModelReducer,
  openHostRefusalSheetModelState,
} from "@/hosts/host-refusal-sheet-reducer";
import {
  clearHostRefusalFailed,
  clearManualHostRefusalOpen,
  dismissHostRefusalSheet,
  getActiveRefusalHostServerId,
  openHostRefusalSheet,
  resolveHostRefusalSheetTarget,
  setHostRefusalFailed,
  setHostRefusalSubmitting,
  useHostRefusalSheetStore,
  type HostRefusalSnapshotSummary,
} from "@/hosts/host-refusal-sheet-state";

function toRefusalSnapshotSummary(
  snapshot: HostRuntimeSnapshot | null,
): HostRefusalSnapshotSummary {
  return {
    rejection: snapshot?.helloRejection ?? null,
    episode: snapshot?.helloRejectionEpisode ?? 0,
    connectionEpoch: snapshot?.connectionEpoch ?? 0,
    isOnline: snapshot?.connectionStatus === "online",
  };
}

/**
 * Mount once at the app root. Auto-pops for the active host when refused, stays quiet for
 * background hosts, and reopens on explicit user action.
 */
export function HostRefusalSheetHost() {
  const activeScopes = useHostRefusalSheetStore((state) => state.activeScopes);
  const manualOpen = useHostRefusalSheetStore((state) => state.manualOpen);
  const submittingServerId = useHostRefusalSheetStore((state) => state.submittingServerId);
  const failedAction = useHostRefusalSheetStore((state) => state.failedAction);
  const dismissedEpisodes = useHostRefusalSheetStore((state) => state.dismissedEpisodes);
  const store = getHostRuntimeStore();
  const pendingConfirmation = useSyncExternalStore(
    (onStoreChange) => store.subscribeHostConfirmation(onStoreChange),
    () => store.getPendingHostConfirmation(),
    () => store.getPendingHostConfirmation(),
  );

  const activeServerId = getActiveRefusalHostServerId(activeScopes);
  const activeSnapshot = useHostRuntimeSnapshot(activeServerId ?? "");
  const manualSnapshot = useHostRuntimeSnapshot(manualOpen?.serverId ?? "");
  const submittingSnapshot = useHostRuntimeSnapshot(submittingServerId ?? "");
  const failedSnapshot = useHostRuntimeSnapshot(failedAction?.serverId ?? "");

  const target = resolveHostRefusalSheetTarget({
    activeServerId,
    activeSnapshot: toRefusalSnapshotSummary(activeSnapshot),
    manualOpen,
    manualSnapshot: toRefusalSnapshotSummary(manualSnapshot),
    submittingServerId,
    submittingSnapshot: toRefusalSnapshotSummary(submittingSnapshot),
    failedAction,
    failedSnapshot: toRefusalSnapshotSummary(failedSnapshot),
    dismissedEpisodes,
    hasPendingConfirmation: pendingConfirmation !== null,
  });

  if (!target) return null;

  return (
    <HostRefusalSheet
      key={target.serverId}
      serverId={target.serverId}
      rejection={target.rejection}
      episode={target.episode}
      preferPassword={target.preferPassword}
      actionErrorMessage={target.actionErrorMessage}
    />
  );
}

function splitOpenUrlFooterAction(
  presentation: HostRefusalPresentation | null,
  showPasswordForm: boolean,
): {
  footerRetryAction: HostRefusalAction | null;
  followUpPresentation: HostRefusalPresentation | null;
} {
  if (!presentation || showPasswordForm || presentation.primaryAction.kind !== "open_url") {
    return { footerRetryAction: null, followUpPresentation: presentation };
  }
  const footerRetryAction =
    presentation.secondaryActions.find((action) => action.kind === "retry") ?? null;
  if (!footerRetryAction) {
    return { footerRetryAction: null, followUpPresentation: presentation };
  }
  const remaining = presentation.secondaryActions.filter((action) => action !== footerRetryAction);
  return {
    footerRetryAction,
    followUpPresentation: { ...presentation, secondaryActions: remaining },
  };
}

interface HostRefusalSheetProps {
  serverId: string;
  rejection: DaemonHelloRejection | null;
  episode: number;
  preferPassword: boolean;
  actionErrorMessage: string | null;
}

function HostRefusalSheet({
  serverId,
  rejection,
  episode,
  preferPassword,
  actionErrorMessage,
}: HostRefusalSheetProps) {
  const { t } = useTranslation();
  const hosts = useHosts();
  const { submitHostPassword } = useHostMutations();
  const runRefusalAction = useHostRefusalAction(serverId);
  const hostName = useMemo(
    () => hosts.find((entry) => entry.serverId === serverId)?.label.trim() || serverId,
    [hosts, serverId],
  );

  const [modelState, dispatch] = useReducer(
    hostRefusalSheetModelReducer,
    rejection,
    openHostRefusalSheetModelState,
  );
  useEffect(() => {
    if (rejection !== null) dispatch({ type: "rejection_synced", rejection });
  }, [rejection]);
  const effectiveRejection = rejection ?? modelState.retainedRejection;
  const { password, isPasswordVisible, isSubmitting, errorMessage, passwordChosenEpisode } =
    modelState;
  // The sheet's own "Enter password" action and `preferPassword` (the same action tapped on an
  // alert) both switch an invite refusal to the password form. The choice belongs to one refusal
  // episode, so a later refusal starts on its own first step.
  const passwordRequested = passwordChosenEpisode === episode || preferPassword;

  const presentation = useMemo(
    () =>
      effectiveRejection
        ? resolveHostRefusal({
            rejection: effectiveRejection,
            hostName,
            t,
            canUpdateApp: true,
            canScanQr: false,
            passwordRequested,
          })
        : null,
    [effectiveRejection, hostName, passwordRequested, t],
  );
  // The resolver decides which step this refusal is on, so the form and its copy cannot disagree.
  const showPasswordForm = presentation?.primaryAction.kind === "enter_password";

  const header = useMemo<SheetHeader>(
    () => ({
      title: presentation?.title ?? "",
      titleTestID: "host-refusal-sheet-title",
      subtitle: hostName,
    }),
    [hostName, presentation?.title],
  );

  const handleDismiss = useCallback(() => {
    if (isSubmitting) return;
    dismissHostRefusalSheet(serverId, episode);
  }, [episode, isSubmitting, serverId]);

  const handlePasswordChange = useCallback((event: ChangeEvent<HTMLInputElement>) => {
    dispatch({ type: "password_changed", value: event.target.value });
  }, []);

  const handleToggleVisibility = useCallback(() => {
    dispatch({ type: "password_visibility_toggled" });
  }, []);

  const handlePasswordSubmit = useCallback(async () => {
    if (isSubmitting) return;
    if (password.length === 0) {
      dispatch({
        type: "submission_error",
        message: t("hostRefusal.passwordSheet.requiredError"),
      });
      return;
    }

    dispatch({ type: "submission_started" });
    setHostRefusalSubmitting(serverId);
    try {
      const result = await submitHostPassword(serverId, password);
      if (result.status === "online") {
        clearManualHostRefusalOpen(serverId);
        clearHostRefusalFailed(serverId);
        return;
      }
      if (result.status === "rejected") {
        clearHostRefusalFailed(serverId);
        if (useHostRefusalSheetStore.getState().manualOpen?.serverId === serverId) {
          openHostRefusalSheet(serverId, { preferPassword: true });
        }
        if (result.rejection.reason === "incorrect_password") {
          dispatch({
            type: "password_rejected",
            message: t("hostRefusal.incorrectPassword.title"),
          });
          return;
        }
        dispatch({ type: "submission_error", message: null });
        return;
      }
      const message = result.message || t("pairing.direct.errors.unableToConnect");
      if (effectiveRejection) {
        setHostRefusalFailed({ serverId, message, rejection: effectiveRejection });
      }
      dispatch({ type: "submission_error", message });
    } finally {
      setHostRefusalSubmitting(null);
      dispatch({ type: "submission_finished" });
    }
  }, [effectiveRejection, isSubmitting, password, serverId, submitHostPassword, t]);

  const handleSubmitPress = useCallback(() => {
    void handlePasswordSubmit();
  }, [handlePasswordSubmit]);

  const handlePasswordKeyDown = useCallback(
    (event: KeyboardEvent<HTMLInputElement>) => {
      if (event.key === "Enter" && !event.nativeEvent.isComposing) {
        void handlePasswordSubmit();
      }
    },
    [handlePasswordSubmit],
  );

  const executeNonPasswordAction = useCallback(
    async (action: HostRefusalAction) => {
      if (isSubmitting) return;
      if (action.kind === "retry") {
        dispatch({ type: "submission_started" });
        setHostRefusalSubmitting(serverId);
        try {
          await getHostRuntimeStore().runProbeCycleNow(serverId, { clearRefusals: true });
          const next = getHostRuntimeStore().getSnapshot(serverId);
          if (next?.connectionStatus === "online") {
            clearManualHostRefusalOpen(serverId);
            clearHostRefusalFailed(serverId);
          } else if (next?.helloRejection) {
            clearHostRefusalFailed(serverId);
          } else {
            const message = next?.lastError?.trim() || t("pairing.direct.errors.unableToConnect");
            if (effectiveRejection) {
              setHostRefusalFailed({
                serverId,
                message,
                rejection: effectiveRejection,
                connectionEpoch: next?.connectionEpoch,
              });
            }
            dispatch({ type: "submission_error", message });
          }
        } finally {
          setHostRefusalSubmitting(null);
          dispatch({ type: "submission_finished" });
        }
        return;
      }
      if (action.kind === "open_url") {
        // Keep the refusal sheet open so the user can retry after finishing sign-in.
        runRefusalAction(action);
        return;
      }
      dismissHostRefusalSheet(serverId, episode);
      runRefusalAction(action);
    },
    [effectiveRejection, episode, isSubmitting, runRefusalAction, serverId, t],
  );

  const handlePrimaryPress = useCallback(() => {
    if (!presentation) return;
    void executeNonPasswordAction(presentation.primaryAction);
  }, [executeNonPasswordAction, presentation]);

  const { footerRetryAction, followUpPresentation } = useMemo(
    () => splitOpenUrlFooterAction(presentation, showPasswordForm),
    [presentation, showPasswordForm],
  );

  const handleRetryPress = useCallback(() => {
    if (!footerRetryAction) return;
    void executeNonPasswordAction(footerRetryAction);
  }, [executeNonPasswordAction, footerRetryAction]);

  const handleFollowUpPress = useCallback(
    (action: HostRefusalAction) => {
      if (action.kind === "enter_password") {
        dispatch({ type: "password_chosen", episode });
        return;
      }
      void executeNonPasswordAction(action);
    },
    [episode, executeNonPasswordAction],
  );

  const primaryButtonLabel = useMemo(() => {
    if (isSubmitting) return t("hostRefusal.passwordSheet.connecting");
    if (showPasswordForm) return t("hostRefusal.passwordSheet.connect");
    return presentation ? getHostRefusalActionLabel(presentation.primaryAction, t) : "";
  }, [isSubmitting, presentation, showPasswordForm, t]);

  const footer = useMemo(
    () => (
      <HostRefusalFooter
        hasFooterRetry={footerRetryAction !== null}
        isSubmitting={isSubmitting}
        showPasswordForm={showPasswordForm}
        primaryButtonLabel={primaryButtonLabel}
        onDismiss={handleDismiss}
        onRetry={handleRetryPress}
        onPrimary={showPasswordForm ? handleSubmitPress : handlePrimaryPress}
      />
    ),
    [
      footerRetryAction,
      handleDismiss,
      handlePrimaryPress,
      handleRetryPress,
      handleSubmitPress,
      isSubmitting,
      primaryButtonLabel,
      showPasswordForm,
    ],
  );

  if (!effectiveRejection || !presentation) return null;

  const shownError = errorMessage ?? actionErrorMessage;

  return (
    <AdaptiveModalSheet
      header={header}
      visible
      onClose={handleDismiss}
      footer={footer}
      desktopMaxWidth={440}
      testID="host-refusal-sheet"
    >
      <div className="flex flex-col gap-4">
        {presentation.description ? (
          <span
            className="text-sm leading-[normal] text-muted-foreground"
            data-testid="host-refusal-sheet-description"
          >
            {presentation.description}
          </span>
        ) : null}

        {presentation.hostMessage ? (
          <div
            className="rounded-lg border bg-muted/40 px-3 py-3 text-sm leading-[normal]"
            data-testid="host-refusal-sheet-host-message"
          >
            {presentation.hostMessage}
          </div>
        ) : null}

        {showPasswordForm ? (
          <Field>
            <FieldLabel>{t("hostRefusal.passwordSheet.label")}</FieldLabel>
            <div className="flex flex-row items-center gap-2">
              <Input
                id="host-password-input"
                type={isPasswordVisible ? "text" : "password"}
                value={password}
                placeholder={t("hostRefusal.passwordSheet.placeholder")}
                autoFocus
                autoCapitalize="none"
                autoCorrect="off"
                disabled={isSubmitting}
                onChange={handlePasswordChange}
                onKeyDown={handlePasswordKeyDown}
                data-testid="host-refusal-password-input"
              />
              <Button
                variant="ghost"
                size="sm"
                type="button"
                onClick={handleToggleVisibility}
                disabled={isSubmitting}
                data-testid="host-password-visibility-toggle"
              >
                {isPasswordVisible
                  ? t("pairing.direct.passwordVisibility.hide")
                  : t("pairing.direct.passwordVisibility.show")}
              </Button>
            </div>
            {shownError ? (
              <Alert variant="destructive" data-testid="host-refusal-error">
                <AlertDescription>{shownError}</AlertDescription>
              </Alert>
            ) : null}
          </Field>
        ) : null}

        {!showPasswordForm && shownError ? (
          <Alert variant="destructive" data-testid="host-refusal-sheet-error">
            <AlertTitle>{shownError}</AlertTitle>
          </Alert>
        ) : null}

        {showPasswordForm || !followUpPresentation ? null : (
          <div className="flex flex-row flex-wrap gap-2">
            <HostRefusalFollowUps
              presentation={followUpPresentation}
              size="default"
              disabled={isSubmitting}
              onAction={handleFollowUpPress}
              testIDPrefix="host-refusal-sheet"
            />
          </div>
        )}
      </div>
    </AdaptiveModalSheet>
  );
}

function HostRefusalFooter({
  hasFooterRetry,
  isSubmitting,
  showPasswordForm,
  primaryButtonLabel,
  onDismiss,
  onRetry,
  onPrimary,
}: {
  hasFooterRetry: boolean;
  isSubmitting: boolean;
  showPasswordForm: boolean;
  primaryButtonLabel: string;
  onDismiss: () => void;
  onRetry: () => void;
  onPrimary: () => void;
}) {
  const { t } = useTranslation();
  return (
    <div className="flex flex-1 flex-row gap-3">
      <Button
        className="flex-1"
        variant="secondary"
        type="button"
        onClick={hasFooterRetry ? onRetry : onDismiss}
        disabled={isSubmitting}
        data-testid={hasFooterRetry ? "host-refusal-sheet-retry" : "host-refusal-sheet-dismiss"}
      >
        {hasFooterRetry ? t("common.actions.retry") : t("common.actions.dismiss")}
      </Button>
      <Button
        className="flex-1"
        variant="default"
        type="button"
        onClick={onPrimary}
        disabled={isSubmitting}
        data-testid={
          showPasswordForm ? "host-refusal-primary" : "host-refusal-sheet-primary-action"
        }
      >
        {primaryButtonLabel}
      </Button>
    </div>
  );
}
