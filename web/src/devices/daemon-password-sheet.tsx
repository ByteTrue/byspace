import {
  useCallback,
  useMemo,
  useState,
  useSyncExternalStore,
  type ChangeEvent,
  type ReactNode,
} from "react";
import { Eye, EyeOff } from "lucide-react";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { Alert, AlertDescription } from "@/ui/alert";
import { RelayLatchWarning } from "./relay-latch-warning";
import { Button } from "@/ui/button";
import { Field, FieldError, FieldLabel } from "@/ui/field";
import { Input } from "@/ui/input";
import { Spinner } from "@/ui/spinner";
import { useToast } from "@/contexts/toast-context";
import { DaemonRpcError } from "@/daemon/daemon-connection";
import { useHostRuntimeConnection } from "@/runtime/host-runtime";
import * as HostRuntime from "@/runtime/host-runtime";
import type { HostProfile } from "@/types/host-connection";
import { useSessionStore } from "@/stores/session-store";
import { confirmDialog } from "@/utils/confirm-dialog";
import {
  openDaemonPasswordForm,
  removesPassword,
  shouldSyncHostProfilePassword,
  type DaemonPasswordFieldErrorCode,
  type DaemonPasswordFormModel,
  type DaemonPasswordFormStep,
  type DaemonPasswordOperation,
} from "./daemon-password-form-model";

function readOptionalHosts(): HostProfile[] {
  const source = HostRuntime as unknown as { useHosts?: () => HostProfile[] };
  return source.useHosts ? source.useHosts() : [];
}

function readOptionalSetHostPassword():
  | ((serverId: string, password: string | null) => Promise<void>)
  | null {
  const source = HostRuntime as unknown as {
    useHostMutations?: () => {
      setHostPassword?: (serverId: string, password: string | null) => Promise<void>;
    };
  };
  if (!source.useHostMutations) return null;
  const mutations = source.useHostMutations();
  return mutations?.setHostPassword ?? null;
}

function translateFieldError(
  code: DaemonPasswordFieldErrorCode | null,
  t: TFunction,
): string | null {
  switch (code) {
    case "current_password_required":
      return t("devices.password.errors.currentRequired");
    case "incorrect_password":
      return t("devices.password.errors.currentIncorrect");
    case "too_short":
      return t("devices.password.errors.tooShort");
    case "too_long":
      return t("devices.password.errors.tooLong");
    case "invalid_password":
      return t("devices.password.errors.invalid");
    case "mismatch":
      return t("devices.password.errors.mismatch");
    default:
      return null;
  }
}

function formatSuccessToast(
  action: DaemonPasswordFormStep,
  disconnectedSessionCount: number,
  t: TFunction,
): string {
  if (removesPassword(action)) {
    return t("devices.password.toast.removed");
  }
  if (action === "set") {
    if (disconnectedSessionCount === 1) {
      return t("devices.password.toast.setDisconnectedOne");
    }
    if (disconnectedSessionCount > 1) {
      return t("devices.password.toast.setDisconnectedOther", { count: disconnectedSessionCount });
    }
    return t("devices.password.toast.set");
  }
  if (disconnectedSessionCount === 1) {
    return t("devices.password.toast.updatedDisconnectedOne");
  }
  if (disconnectedSessionCount > 1) {
    return t("devices.password.toast.updatedDisconnectedOther", {
      count: disconnectedSessionCount,
    });
  }
  return t("devices.password.toast.updated");
}

function extractRpcError(
  error: unknown,
  fallbackMessage: string,
): { code?: string; message: string } {
  if (error instanceof DaemonRpcError) {
    return { code: error.code, message: error.detail || error.message || fallbackMessage };
  }
  if (error instanceof Error) {
    return { message: error.message || fallbackMessage };
  }
  return { message: fallbackMessage };
}

function resolvePrimaryButtonLabel(
  step: DaemonPasswordFormStep,
  submitting: boolean,
  t: TFunction,
): string {
  if (step === "disableAccessControl") {
    return submitting ? t("devices.access.disabling") : t("devices.access.disableConfirm");
  }
  if (step === "set") {
    return submitting ? t("devices.password.setting") : t("devices.password.setAction");
  }
  if (step === "change") {
    return submitting ? t("devices.password.saving") : t("devices.password.saveAction");
  }
  return submitting ? t("devices.password.removing") : t("devices.password.removeAction");
}

// On a host with accounts, a password comes with access control, which outlives its removal.
function removeWarningKey(hasAccounts: boolean) {
  return hasAccounts
    ? "devices.password.removeWarningKeepsAccessControl"
    : "devices.password.removeWarning";
}

function stepBannerKey(input: { step: DaemonPasswordFormStep; hasAccounts: boolean }): string {
  if (input.step === "disableAccessControl") return "devices.access.disableRemovePasswordMessage";
  if (input.step === "remove") return removeWarningKey(input.hasAccounts);
  if (input.step === "change") return "devices.password.changeInfo";
  return input.hasAccounts ? "devices.password.setInfoAccessControl" : "devices.password.setInfo";
}

function DaemonPasswordStepBanner({
  serverId,
  step,
  hasAccounts,
}: {
  serverId: string;
  step: DaemonPasswordFormStep;
  hasAccounts: boolean;
}) {
  const { t } = useTranslation();
  const removing = removesPassword(step);
  return (
    <>
      <Alert
        variant={removing ? "destructive" : "default"}
        data-testid={removing ? "daemon-password-remove-warning" : "daemon-password-info"}
      >
        <AlertDescription>{t(stepBannerKey({ step, hasAccounts }))}</AlertDescription>
      </Alert>
      {step === "set" && hasAccounts ? <RelayLatchWarning serverId={serverId} /> : null}
    </>
  );
}

interface PasswordInputFieldProps {
  label: string;
  value: string;
  showPassword: boolean;
  onChangeText: (value: string) => void;
  onToggleShow: () => void;
  error: string | null;
  disabled: boolean;
  autoFocus?: boolean;
  testID: string;
}

function PasswordInputField(props: PasswordInputFieldProps) {
  const { t } = useTranslation();
  const handleChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => props.onChangeText(event.target.value),
    [props],
  );
  let revealIcon: ReactNode;
  if (props.showPassword) {
    revealIcon = <EyeOff className="size-4" />;
  } else {
    revealIcon = <Eye className="size-4" />;
  }
  return (
    <Field data-testid={`${props.testID}-field`} data-invalid={Boolean(props.error)}>
      <FieldLabel htmlFor={props.testID}>{props.label}</FieldLabel>
      <div className="flex flex-row items-center gap-2">
        <div className="min-w-0 flex-1">
          <Input
            id={props.testID}
            data-testid={props.testID}
            type={props.showPassword ? "text" : "password"}
            value={props.value}
            onChange={handleChange}
            autoFocus={props.autoFocus}
            autoCapitalize="none"
            autoCorrect="off"
            autoComplete="off"
            disabled={props.disabled}
            aria-invalid={Boolean(props.error)}
            aria-label={props.label}
          />
        </div>
        <Button
          variant="ghost"
          size="icon-sm"
          type="button"
          onClick={props.onToggleShow}
          disabled={props.disabled}
          aria-label={props.showPassword ? t("devices.password.hide") : t("devices.password.show")}
          data-testid={`${props.testID}-toggle`}
        >
          {revealIcon}
        </Button>
      </div>
      {props.error ? <FieldError role="alert">{props.error}</FieldError> : null}
    </Field>
  );
}

export interface DaemonPasswordServerInfo {
  features?: {
    daemonAccounts?: boolean;
    daemonPasswordManagement?: boolean;
  };
  localCredentialAuth?: boolean;
  passwordConfigured?: boolean;
  passwordManagedByEnv?: boolean;
}

export interface DaemonPasswordFormContentProps {
  serverId: string;
  operation: DaemonPasswordOperation;
  serverInfo?: DaemonPasswordServerInfo | null;
  model?: DaemonPasswordFormModel;
  onCancel: () => void;
  onCompleted: () => void;
}

export function DaemonPasswordFormContent({
  serverId,
  operation,
  serverInfo: serverInfoOverride,
  model: externalModel,
  onCancel,
  onCompleted,
}: DaemonPasswordFormContentProps) {
  const { t } = useTranslation();
  const toast = useToast();
  const connection = useHostRuntimeConnection(serverId);
  const hosts = readOptionalHosts();
  const setHostPassword = readOptionalSetHostPassword();
  const storedServerInfo = useSessionStore((state) => state.sessions[serverId]?.serverInfo ?? null);
  const serverInfo = serverInfoOverride ?? storedServerInfo;
  const host = useMemo(
    () => hosts.find((item) => item.serverId === serverId) ?? null,
    [hosts, serverId],
  );
  const isLocalCredential = serverInfo?.localCredentialAuth === true;
  const hasAccounts = serverInfo?.features?.daemonAccounts === true;

  const [internalModel] = useState(() =>
    openDaemonPasswordForm({ mode: operation.mode, isLocalCredential }),
  );
  const model = externalModel ?? internalModel;
  const state = useSyncExternalStore(model.subscribe, model.getState, model.getState);

  const syncProfilePasswordIfNeeded = useCallback(
    async (nextPassword: string | null) => {
      if (
        !shouldSyncHostProfilePassword({
          localCredentialAuth: serverInfo?.localCredentialAuth === true,
          connections: host?.connections ?? [],
        })
      ) {
        return;
      }
      if (setHostPassword) await setHostPassword(serverId, nextPassword);
    },
    [host?.connections, serverId, serverInfo?.localCredentialAuth, setHostPassword],
  );

  const executeMutation = useCallback(
    async (
      action: DaemonPasswordFormStep,
      payload: { password: string | null; currentPassword?: string },
    ) => {
      if (!connection) {
        model.finishSubmitError({ message: t("workspace.terminal.hostDisconnected") });
        return;
      }
      let disconnectedSessionCount = 0;
      const changeOnHost = async () => {
        const result = await connection.setDaemonPassword(payload);
        disconnectedSessionCount = result.disconnectedSessionCount;
      };
      // Saving it reconnects the host and retires the connection, so it is the last step.
      const saveOnThisDevice = () => syncProfilePasswordIfNeeded(payload.password);
      try {
        if (operation.mode !== "disableAccessControl") {
          await changeOnHost();
          try {
            await saveOnThisDevice();
          } catch (error) {
            toast.error(extractRpcError(error, t("common.errors.unableToSave")).message);
          }
        } else {
          const outcome = await operation.disableAccessControl({
            remove: changeOnHost,
            forget: saveOnThisDevice,
          });
          if (outcome.status === "busy") {
            model.finishSubmitError({ message: t("devices.access.changeError") });
            return;
          }
          if (outcome.status === "incomplete") {
            // Forgetting the password reconnects, which drops this form, so say it outside.
            toast.error(extractRpcError(outcome.error, t("common.errors.unableToSave")).message);
            onCompleted();
            return;
          }
        }
        model.finishSubmitSuccess();
        toast.show(formatSuccessToast(action, disconnectedSessionCount, t), {
          variant: "success",
        });
        onCompleted();
      } catch (error) {
        model.finishSubmitError(extractRpcError(error, t("common.errors.unableToSave")));
      }
    },
    [connection, model, onCompleted, operation, syncProfilePasswordIfNeeded, t, toast],
  );

  const handleSubmit = useCallback(() => {
    const attempt = model.beginSubmit();
    if (!attempt.valid) return;
    void executeMutation(state.step, attempt.payload);
  }, [executeMutation, model, state.step]);

  const handleSubmitClick = useCallback(() => {
    handleSubmit();
  }, [handleSubmit]);

  const handleRequestRemove = useCallback(() => {
    if (state.submitting) return;
    if (!state.isLocalCredential) {
      model.enterRemoveStep();
      return;
    }
    void (async () => {
      const confirmed = await confirmDialog({
        title: t("devices.password.removeTitle"),
        message: t(removeWarningKey(hasAccounts)),
        confirmLabel: t("devices.password.removeAction"),
        cancelLabel: t("common.actions.cancel"),
        destructive: true,
      });
      if (!confirmed) return;
      model.enterRemoveStep();
      const attempt = model.beginSubmit();
      if (!attempt.valid) return;
      await executeMutation("remove", attempt.payload);
    })();
  }, [executeMutation, hasAccounts, model, state.isLocalCredential, state.submitting, t]);

  const removing = removesPassword(state.step);
  const showCurrentPassword = (state.step === "change" || removing) && !state.isLocalCredential;
  const primaryLabel = resolvePrimaryButtonLabel(state.step, state.submitting, t);
  return (
    <div className="flex flex-col gap-4" data-testid={`daemon-password-form-${state.step}`}>
      <DaemonPasswordStepBanner serverId={serverId} step={state.step} hasAccounts={hasAccounts} />

      {showCurrentPassword ? (
        <PasswordInputField
          label={t("devices.password.fields.current")}
          value={state.currentPassword}
          showPassword={state.showCurrentPassword}
          onChangeText={model.setCurrentPassword}
          onToggleShow={model.toggleShowCurrentPassword}
          error={translateFieldError(state.fieldErrors.currentPassword, t)}
          disabled={state.submitting}
          autoFocus
          testID="daemon-password-current-input"
        />
      ) : null}

      {!removing ? (
        <>
          <PasswordInputField
            label={t("devices.password.fields.new")}
            value={state.newPassword}
            showPassword={state.showNewPassword}
            onChangeText={model.setNewPassword}
            onToggleShow={model.toggleShowNewPassword}
            error={translateFieldError(state.fieldErrors.newPassword, t)}
            disabled={state.submitting}
            autoFocus={!showCurrentPassword}
            testID="daemon-password-new-input"
          />
          <PasswordInputField
            label={
              state.step === "set"
                ? t("devices.password.fields.confirm")
                : t("devices.password.fields.confirmNew")
            }
            value={state.confirmPassword}
            showPassword={state.showConfirmPassword}
            onChangeText={model.setConfirmPassword}
            onToggleShow={model.toggleShowConfirmPassword}
            error={translateFieldError(state.fieldErrors.confirmPassword, t)}
            disabled={state.submitting}
            testID="daemon-password-confirm-input"
          />
        </>
      ) : null}

      {state.submitError ? (
        <Alert variant="destructive">
          <AlertDescription data-testid="daemon-password-submit-error">
            {state.submitError}
          </AlertDescription>
        </Alert>
      ) : null}

      <div className="flex flex-row gap-3">
        <Button
          variant="secondary"
          className="flex-1"
          onClick={state.step === "remove" ? model.backToChangeStep : onCancel}
          disabled={state.submitting}
          data-testid="daemon-password-cancel-button"
        >
          {t("common.actions.cancel")}
        </Button>
        <Button
          variant={removing ? "destructive" : "default"}
          className="flex-1"
          onClick={handleSubmitClick}
          disabled={state.submitting}
          data-testid="daemon-password-submit-button"
        >
          {state.submitting ? <Spinner data-icon="inline-start" /> : null}
          {primaryLabel}
        </Button>
      </div>

      {state.step === "change" ? (
        <div className="flex flex-col gap-3">
          <div className="h-px bg-border" />
          <Button
            variant="ghost"
            className="text-destructive"
            onClick={handleRequestRemove}
            disabled={state.submitting}
            data-testid="daemon-password-remove-trigger"
          >
            {t("devices.password.removeAction")}
          </Button>
        </div>
      ) : null}
    </div>
  );
}

export interface DaemonPasswordSheetProps {
  serverId: string;
  visible: boolean;
  operation: DaemonPasswordOperation;
  serverInfo?: DaemonPasswordServerInfo | null;
  onClose: () => void;
}

export function DaemonPasswordSheet({
  serverId,
  visible,
  operation,
  serverInfo,
  onClose,
}: DaemonPasswordSheetProps) {
  if (!visible) return null;
  return (
    <DaemonPasswordSheetOpen
      key={`${serverId}:${operation.mode}`}
      serverId={serverId}
      operation={operation}
      serverInfo={serverInfo}
      onClose={onClose}
    />
  );
}

function DaemonPasswordSheetOpen({
  serverId,
  operation,
  serverInfo,
  onClose,
}: Omit<DaemonPasswordSheetProps, "visible">) {
  const { t } = useTranslation();
  const storedLocalCredential = useSessionStore(
    (state) => state.sessions[serverId]?.serverInfo?.localCredentialAuth === true,
  );
  const isLocalCredential = serverInfo?.localCredentialAuth ?? storedLocalCredential;
  const [model] = useState(() =>
    openDaemonPasswordForm({ mode: operation.mode, isLocalCredential }),
  );
  const state = useSyncExternalStore(model.subscribe, model.getState, model.getState);

  const handleClose = useCallback(() => {
    if (state.submitting) return;
    onClose();
  }, [onClose, state.submitting]);

  const header = useMemo<SheetHeader>(() => {
    if (state.step === "disableAccessControl") {
      return { title: t("devices.access.disableTitle") };
    }
    if (state.step === "remove") {
      return {
        title: t("devices.password.removeTitle"),
        back: {
          onPress: model.backToChangeStep,
          label: t("common.actions.back"),
        },
      };
    }
    return {
      title:
        state.step === "set" ? t("devices.password.setTitle") : t("devices.password.changeTitle"),
    };
  }, [model.backToChangeStep, state.step, t]);

  return (
    <AdaptiveModalSheet
      header={header}
      visible
      onClose={handleClose}
      desktopMaxWidth={440}
      testID="daemon-password-sheet"
    >
      <DaemonPasswordFormContent
        serverId={serverId}
        operation={operation}
        serverInfo={serverInfo}
        model={model}
        onCancel={handleClose}
        onCompleted={onClose}
      />
    </AdaptiveModalSheet>
  );
}
