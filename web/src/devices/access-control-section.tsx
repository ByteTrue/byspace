import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type ReactNode,
} from "react";
import { useTranslation } from "react-i18next";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { Alert, AlertDescription } from "@/ui/alert";
import { Button } from "@/ui/button";
import { Input } from "@/ui/input";
import {
  SettingsCard,
  SettingsCollapsibleRow,
  SettingsRow,
  SettingsSection,
  SettingsSwitch,
} from "@/components/settings";
import { useToast } from "@/contexts/toast-context";
import { getAppDeviceKeyStore } from "./device-key-store";
import type {
  AccessAccountEntry,
  AccessStatusPayload,
  DaemonConnection,
} from "@/daemon/daemon-connection";
import type { AccessInvitationSummary, DaemonSessionSummary } from "@/protocol/messages";
import { useHostRuntimeConnection } from "@/runtime/host-runtime";
import { formatAuthMethodLabel, formatDurationLabel, formatSessionTitle } from "./device-display";
import { describeInviteExpiry, type InviteExpiry } from "./invite-form-model";
import { PairOrInviteModal } from "./pair-or-invite-modal";

type AccessLoadState =
  | { status: "loading" }
  | {
      status: "ready";
      policy: AccessStatusPayload["policy"];
      currentAccount: AccessStatusPayload["currentAccount"];
      accounts: readonly AccessAccountEntry[];
      invitations?: readonly AccessInvitationSummary[];
    }
  | { status: "error"; message: string };

interface AccessCredentialView {
  id: string;
  label: string;
  publicKeyB64?: string;
  lastUsedAt: string;
  revokedAt: string | null;
}

interface AccessAccountView {
  id: string;
  label: string;
  avatarRevision: string | null;
  permissions?: readonly string[];
  credentials?: readonly AccessCredentialView[];
}

export function canManageDaemonAccess(permissions: readonly string[] | undefined): boolean {
  return permissions === undefined || permissions.includes("access.manage");
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function enableHintFor(
  t: (key: string) => string,
  input: { managedByEnv: boolean; passwordConfigured: boolean },
): string {
  if (input.managedByEnv) return t("devices.access.enableEnvHint");
  if (input.passwordConfigured) return t("devices.access.enableHintPassword");
  return t("devices.access.enableHint");
}

function AccountAvatar({
  connection,
  account,
}: {
  connection: DaemonConnection;
  account: Pick<AccessAccountEntry, "id" | "label" | "avatarRevision">;
}) {
  const [source, setSource] = useState<{ data: string; mimeType: string } | null>(null);
  useEffect(() => {
    let active = true;
    if (!account.avatarRevision) {
      setSource(null);
      return undefined;
    }
    void connection
      .getAccessAccountAvatar(account.id)
      .then((payload) => {
        if (!active) return undefined;
        if (payload.avatarRevision !== account.avatarRevision || !payload.avatar) {
          setSource(null);
          return undefined;
        }
        setSource(payload.avatar);
        return undefined;
      })
      .catch(() => {
        if (active) setSource(null);
      });
    return () => {
      active = false;
    };
  }, [account.avatarRevision, account.id, connection]);
  if (source) {
    return (
      <img
        src={`data:${source.mimeType};base64,${source.data}`}
        alt=""
        className="size-8 rounded-full object-cover"
        data-testid={`devices-account-avatar-${account.id}`}
      />
    );
  }
  return (
    <span
      className="flex size-8 items-center justify-center rounded-full bg-muted text-xs font-medium text-muted-foreground"
      data-testid={`devices-account-avatar-fallback-${account.id}`}
    >
      {account.label.trim().slice(0, 1).toUpperCase() || "?"}
    </span>
  );
}

function useDaemonAccess(
  connection: DaemonConnection | null,
  enabled: boolean,
): { state: AccessLoadState; reload: () => void } {
  const [state, setState] = useState<AccessLoadState>({ status: "loading" });
  const loadRef = useRef<() => void>(() => undefined);

  useEffect(() => {
    if (!enabled || !connection) {
      setState({ status: "loading" });
      return undefined;
    }
    let active = true;
    let subscriptionId: string | null = null;
    let accounts: AccessAccountEntry[] = [];
    let invitations: AccessInvitationSummary[] | undefined;
    let status: AccessStatusPayload | null = null;
    const publish = () => {
      if (!active || !status) return;
      setState({
        status: "ready",
        policy: status.policy,
        currentAccount: status.currentAccount,
        accounts,
        ...(invitations !== undefined ? { invitations } : {}),
      });
    };
    const load = () => {
      void Promise.all([
        connection.getAccessStatus(),
        connection.listAccessAccounts({ observe: true }),
      ])
        .then(([nextStatus, list]) => {
          if (!active) return undefined;
          status = nextStatus;
          accounts = list.accounts;
          invitations = list.invitations;
          subscriptionId = list.subscriptionId ?? null;
          publish();
          return undefined;
        })
        .catch((error: unknown) => {
          if (!active) return;
          setState({ status: "error", message: errorMessage(error) });
        });
    };
    loadRef.current = load;
    const unsubscribe = connection.on("access.accounts.changed", (message) => {
      if (!active) return;
      if (subscriptionId !== null && message.payload.subscriptionId !== subscriptionId) return;
      accounts = message.payload.accounts;
      invitations = message.payload.invitations;
      publish();
    });
    load();
    return () => {
      active = false;
      loadRef.current = () => undefined;
      unsubscribe();
      void connection.listAccessAccounts({ observe: false }).catch(() => undefined);
    };
  }, [connection, enabled]);

  const reload = useCallback(() => {
    loadRef.current();
  }, []);

  return { state, reload };
}

function ImpactSessionRow({ session }: { session: DaemonSessionSummary }) {
  const { t } = useTranslation();
  const title = formatSessionTitle(session, t);
  const hint = `${formatAuthMethodLabel(session.authMethod, t)} · ${title}`;
  return (
    <SettingsRow label={title} hint={hint} testID={`access-impact-session-${session.sessionId}`} />
  );
}

function DeviceRow({
  device,
  canRevoke,
  isThisDevice,
  nowMs,
  onRevoke,
}: {
  device: AccessCredentialView;
  canRevoke: boolean;
  isThisDevice: boolean;
  nowMs: number;
  onRevoke: (credentialId: string) => void;
}) {
  const { t } = useTranslation();
  const handleRevoke = useCallback(() => {
    onRevoke(device.id);
  }, [device.id, onRevoke]);
  const revokeButton = useMemo(
    () =>
      canRevoke ? (
        <Button
          variant="outline"
          size="sm"
          data-testid={`devices-revoke-device-${device.id}`}
          onClick={handleRevoke}
        >
          {t("devices.access.revoke")}
        </Button>
      ) : undefined,
    [canRevoke, device.id, handleRevoke, t],
  );
  return (
    <SettingsRow
      label={device.label || t("devices.kind.client")}
      hint={
        isThisDevice
          ? t("devices.connected.thisDevice")
          : formatDurationLabel(device.lastUsedAt, nowMs, t)
      }
      testID={`devices-device-${device.id}`}
      right={revokeButton}
    />
  );
}

function AccountRow({
  connection,
  account,
  own,
  canManage,
  nowMs,
  thisDevicePublicKey,
  onEdit,
  onAddDevice,
}: {
  connection: DaemonConnection;
  account: AccessAccountView;
  own: boolean;
  canManage: boolean;
  nowMs: number;
  thisDevicePublicKey: string | null;
  onEdit: (account: AccessAccountEntry) => void;
  onAddDevice?: (account: AccessAccountEntry) => void;
}) {
  const { t } = useTranslation();
  const toast = useToast();
  const devices = useMemo(
    () => (account.credentials ?? []).filter((credential) => credential.revokedAt === null),
    [account.credentials],
  );
  const roleLabel =
    account.id === "owner" || account.permissions?.includes("access.manage")
      ? t("devices.access.roleOwner")
      : t("devices.access.roleCollaborator");
  const summary =
    devices.length === 0
      ? `${roleLabel} · ${t("devices.access.deviceCountNone")}`
      : `${roleLabel} · ${t("devices.access.deviceCount", { count: devices.length })}`;
  const canRevokeAccount = canManage && !own && account.id !== "owner";

  const handleRevokeDevice = useCallback(
    (credentialId: string) => {
      void connection
        .revokeAccessCredential(credentialId)
        .then(() => {
          toast.show(t("devices.access.deviceRevoked"));
          return undefined;
        })
        .catch((cause: unknown) => toast.error(errorMessage(cause)));
    },
    [connection, toast, t],
  );
  const handleRevokeAccount = useCallback(() => {
    void connection
      .revokeAccessAccount(account.id)
      .then(() => {
        toast.show(t("devices.access.accountRevoked"));
        return undefined;
      })
      .catch((cause: unknown) => toast.error(errorMessage(cause)));
  }, [account.id, connection, toast, t]);
  const handleEdit = useCallback(() => {
    onEdit(account as AccessAccountEntry);
  }, [account, onEdit]);
  const handleAddDevice = useCallback(() => {
    onAddDevice?.(account as AccessAccountEntry);
  }, [account, onAddDevice]);

  const avatar = useMemo(
    () => <AccountAvatar connection={connection} account={account} />,
    [account, connection],
  );
  const deviceRows = useMemo(
    () =>
      devices.map((device) => {
        const isThisDevice =
          thisDevicePublicKey !== null &&
          device.publicKeyB64 !== undefined &&
          device.publicKeyB64 === thisDevicePublicKey;
        return (
          <DeviceRow
            key={device.id}
            device={device}
            isThisDevice={isThisDevice}
            canRevoke={canManage && !isThisDevice && (account.id !== "owner" || own)}
            nowMs={nowMs}
            onRevoke={handleRevokeDevice}
          />
        );
      }),
    [account.id, canManage, devices, handleRevokeDevice, nowMs, own, thisDevicePublicKey],
  );
  const actionRows = useMemo(
    () => (
      <>
        {canRevokeAccount ? (
          <SettingsRow
            label={t("devices.access.actions")}
            testID={`devices-account-actions-${account.id}`}
          >
            <Button
              variant="outline"
              size="sm"
              data-testid={`devices-revoke-account-${account.id}`}
              onClick={handleRevokeAccount}
            >
              {t("devices.access.revokeAccess")}
            </Button>
          </SettingsRow>
        ) : null}
        {!own && canRevokeAccount && onAddDevice ? (
          <SettingsRow
            label={t("devices.access.actions")}
            testID={`devices-add-device-row-${account.id}`}
          >
            <Button
              variant="outline"
              size="sm"
              data-testid={`devices-add-device-${account.id}`}
              onClick={handleAddDevice}
            >
              {t("devices.access.addDevice")}
            </Button>
          </SettingsRow>
        ) : null}
        {own ? (
          <SettingsRow label={t("devices.access.actions")} testID="devices-account-actions-self">
            <Button
              variant="outline"
              size="sm"
              data-testid="devices-edit-profile"
              onClick={handleEdit}
            >
              {t("devices.access.editProfile")}
            </Button>
          </SettingsRow>
        ) : null}
      </>
    ),
    [
      account,
      canRevokeAccount,
      handleAddDevice,
      handleEdit,
      handleRevokeAccount,
      onAddDevice,
      own,
      t,
    ],
  );

  return (
    <SettingsCollapsibleRow
      label={account.label}
      leading={avatar}
      summary={summary}
      defaultExpanded={own}
      testID={`devices-account-${account.id}`}
    >
      {deviceRows}
      {devices.length === 0 ? <SettingsRow label={t("devices.access.deviceCountNone")} /> : null}
      {actionRows}
    </SettingsCollapsibleRow>
  );
}

function SheetActions({
  busy,
  confirmLabel,
  busyLabel,
  confirmTestID,
  cancelTestID,
  onCancel,
  onConfirm,
}: {
  busy: boolean;
  confirmLabel: string;
  busyLabel: string;
  confirmTestID: string;
  cancelTestID: string;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  const { t } = useTranslation();
  return (
    <div className="mt-4 flex justify-end gap-2">
      <Button variant="secondary" disabled={busy} data-testid={cancelTestID} onClick={onCancel}>
        {t("common.actions.cancel")}
      </Button>
      <Button disabled={busy} data-testid={confirmTestID} onClick={onConfirm}>
        {busy ? busyLabel : confirmLabel}
      </Button>
    </div>
  );
}

function EnableAccessSheet({
  impact,
  busy,
  error,
  onConfirm,
  onClose,
}: {
  impact: { stays: DaemonSessionSummary[]; disconnects: DaemonSessionSummary[] } | null;
  busy: boolean;
  error: string | null;
  onConfirm: () => void;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const header = useMemo<SheetHeader>(
    () => ({
      title: t("devices.accessImpact.enableTitle"),
      subtitle: t("devices.accessImpact.enableIntro"),
    }),
    [t],
  );
  const handleClose = useCallback(() => {
    if (!busy) onClose();
  }, [busy, onClose]);
  const content = useMemo(() => {
    if (!impact) {
      return (
        <span
          className="text-sm text-muted-foreground"
          data-testid="enable-access-control-clients-pending"
        >
          {t("devices.accessImpact.clientsLoading")}
        </span>
      );
    }
    return (
      <>
        {impact.stays.length > 0 ? (
          <SettingsSection title={t("devices.accessImpact.staysConnected")} flush>
            <SettingsCard testID="enable-access-control-stays">
              {impact.stays.map((session) => (
                <ImpactSessionRow key={session.sessionId} session={session} />
              ))}
            </SettingsCard>
          </SettingsSection>
        ) : null}
        {impact.disconnects.length > 0 ? (
          <SettingsSection title={t("devices.accessImpact.disconnects")} flush>
            <SettingsCard testID="enable-access-control-disconnects">
              {impact.disconnects.map((session) => (
                <ImpactSessionRow key={session.sessionId} session={session} />
              ))}
            </SettingsCard>
          </SettingsSection>
        ) : null}
      </>
    );
  }, [impact, t]);
  return (
    <AdaptiveModalSheet
      visible
      onClose={handleClose}
      dismissable={!busy}
      header={header}
      testID="enable-access-control-sheet"
      desktopMaxWidth={440}
    >
      {content}
      {error ? (
        <Alert variant="destructive" data-testid="enable-access-control-error">
          <AlertDescription>{error}</AlertDescription>
        </Alert>
      ) : null}
      <SheetActions
        busy={busy}
        confirmLabel={t("devices.accessImpact.enableConfirm")}
        busyLabel={t("devices.accessImpact.enabling")}
        confirmTestID="enable-access-control-confirm"
        cancelTestID="enable-access-control-cancel"
        onCancel={onClose}
        onConfirm={onConfirm}
      />
    </AdaptiveModalSheet>
  );
}

function DisableAccessSheet({
  relayRequiresAuth,
  removePassword,
  busy,
  error,
  onConfirm,
  onClose,
}: {
  relayRequiresAuth: boolean;
  removePassword: boolean;
  busy: boolean;
  error: string | null;
  onConfirm: () => void;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const header = useMemo<SheetHeader>(
    () => ({
      title: t("devices.access.disableTitle"),
      subtitle: removePassword
        ? t("devices.access.disableRemovePasswordMessage")
        : t("devices.access.disableMessage"),
    }),
    [removePassword, t],
  );
  const handleClose = useCallback(() => {
    if (!busy) onClose();
  }, [busy, onClose]);
  return (
    <AdaptiveModalSheet
      visible
      onClose={handleClose}
      dismissable={!busy}
      header={header}
      testID="disable-access-control-sheet"
      desktopMaxWidth={440}
    >
      {relayRequiresAuth ? (
        <span className="text-sm text-muted-foreground">
          {t("devices.access.disableRelayNote")}
        </span>
      ) : null}
      {error ? (
        <Alert variant="destructive" data-testid="disable-access-control-error">
          <AlertDescription>{error}</AlertDescription>
        </Alert>
      ) : null}
      <SheetActions
        busy={busy}
        confirmLabel={t("devices.access.disableConfirm")}
        busyLabel={t("devices.access.disabling")}
        confirmTestID="disable-access-control-confirm"
        cancelTestID="disable-access-control-cancel"
        onCancel={onClose}
        onConfirm={onConfirm}
      />
    </AdaptiveModalSheet>
  );
}

function RelayUpgradeSheet({
  busy,
  error,
  onConfirm,
  onClose,
}: {
  busy: boolean;
  error: string | null;
  onConfirm: () => void;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const header = useMemo<SheetHeader>(
    () => ({
      title: t("devices.accessImpact.relayTitle"),
      subtitle: t("devices.accessImpact.relayIntro"),
    }),
    [t],
  );
  const handleClose = useCallback(() => {
    if (!busy) onClose();
  }, [busy, onClose]);
  return (
    <AdaptiveModalSheet
      visible
      onClose={handleClose}
      dismissable={!busy}
      header={header}
      testID="require-relay-invites-sheet"
      desktopMaxWidth={440}
    >
      {error ? (
        <Alert variant="destructive">
          <AlertDescription>{error}</AlertDescription>
        </Alert>
      ) : null}
      <SheetActions
        busy={busy}
        confirmLabel={t("devices.accessImpact.relayConfirm")}
        busyLabel={t("devices.accessImpact.relayConfirming")}
        confirmTestID="require-relay-invites-confirm"
        cancelTestID="require-relay-invites-cancel"
        onCancel={onClose}
        onConfirm={onConfirm}
      />
    </AdaptiveModalSheet>
  );
}

function EditProfileSheet({
  connection,
  account,
  onClose,
}: {
  connection: DaemonConnection;
  account: AccessAccountEntry;
  onClose: () => void;
}): ReactNode {
  const { t } = useTranslation();
  const toast = useToast();
  const [label, setLabel] = useState(account.label);
  const [avatarRevision, setAvatarRevision] = useState(account.avatarRevision);
  const [uploading, setUploading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const fileRef = useRef<HTMLInputElement | null>(null);
  const header = useMemo<SheetHeader>(() => ({ title: t("devices.access.editProfile") }), [t]);

  const uploadAvatar = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      const file = event.target.files?.[0];
      if (!file) return;
      setUploading(true);
      setError(null);
      const reader = new FileReader();
      reader.addEventListener(
        "error",
        () => {
          setUploading(false);
          setError(t("devices.access.avatarInvalid"));
        },
        { once: true },
      );
      reader.addEventListener(
        "load",
        () => {
          const value = typeof reader.result === "string" ? reader.result : "";
          const comma = value.indexOf(",");
          const data = comma >= 0 ? value.slice(comma + 1) : "";
          void connection
            .setAccessAccountAvatar({ source: { type: "upload", data } })
            .then((result) => {
              setAvatarRevision(result.avatarRevision);
              toast.show(t("devices.access.avatarSaved"));
              return undefined;
            })
            .catch((cause: unknown) => setError(errorMessage(cause)))
            .finally(() => setUploading(false));
        },
        { once: true },
      );
      reader.readAsDataURL(file);
    },
    [connection, toast, t],
  );

  const removeAvatar = useCallback(() => {
    setUploading(true);
    setError(null);
    void connection
      .setAccessAccountAvatar({ source: { type: "default" } })
      .then((result) => {
        setAvatarRevision(result.avatarRevision);
        return undefined;
      })
      .catch((cause: unknown) => setError(errorMessage(cause)))
      .finally(() => setUploading(false));
  }, [connection]);

  const saveLabel = useCallback(() => {
    const trimmed = label.trim();
    if (!trimmed) {
      setError(t("devices.access.nameRequired"));
      return;
    }
    setError(null);
    void connection
      .updateAccessAccount({ label: trimmed })
      .then(() => {
        toast.show(t("devices.access.profileSaved"));
        onClose();
        return undefined;
      })
      .catch((cause: unknown) => setError(errorMessage(cause)));
  }, [connection, label, onClose, toast, t]);

  const handleLabelChange = useCallback((event: ChangeEvent<HTMLInputElement>) => {
    setLabel(event.target.value);
  }, []);
  const chooseAvatar = useCallback(() => {
    fileRef.current?.click();
  }, []);

  const avatarAccount = useMemo(
    () => ({ id: account.id, label, avatarRevision }),
    [account.id, avatarRevision, label],
  );
  const avatarRow = useMemo(
    () => (
      <div className="flex items-center gap-3">
        <AccountAvatar connection={connection} account={avatarAccount} />
        <input
          ref={fileRef}
          type="file"
          accept="image/png,image/jpeg,image/gif,image/webp,image/x-icon"
          className="hidden"
          data-testid="devices-profile-avatar-input"
          onChange={uploadAvatar}
        />
        <Button
          variant="outline"
          size="sm"
          disabled={uploading}
          data-testid="devices-profile-choose-avatar"
          onClick={chooseAvatar}
        >
          {t("devices.access.changeAvatar")}
        </Button>
        {avatarRevision ? (
          <Button
            variant="outline"
            size="sm"
            disabled={uploading}
            data-testid="devices-profile-remove-avatar"
            onClick={removeAvatar}
          >
            {t("devices.access.removeAvatar")}
          </Button>
        ) : null}
      </div>
    ),
    [
      avatarAccount,
      avatarRevision,
      chooseAvatar,
      connection,
      removeAvatar,
      t,
      uploadAvatar,
      uploading,
    ],
  );

  return (
    <AdaptiveModalSheet
      visible
      onClose={onClose}
      header={header}
      testID="devices-profile-sheet"
      desktopMaxWidth={420}
    >
      <div className="flex flex-col gap-3">
        {avatarRow}
        <label className="text-sm font-medium" htmlFor="devices-profile-label">
          {t("devices.access.profileName")}
        </label>
        <Input
          id="devices-profile-label"
          data-testid="devices-profile-label"
          value={label}
          onChange={handleLabelChange}
        />
        {error ? (
          <Alert variant="destructive">
            <AlertDescription>{error}</AlertDescription>
          </Alert>
        ) : null}
        <SheetActions
          busy={false}
          confirmLabel={t("common.actions.save")}
          busyLabel={t("common.actions.save")}
          confirmTestID="devices-profile-save"
          cancelTestID="devices-profile-cancel"
          onCancel={onClose}
          onConfirm={saveLabel}
        />
      </div>
    </AdaptiveModalSheet>
  );
}

type AccessSheet =
  | { kind: "enable" }
  | { kind: "disable" }
  | { kind: "relay" }
  | { kind: "edit"; account: AccessAccountEntry }
  | null;

function inviteExpiryKey(unit: InviteExpiry["unit"]): string {
  if (unit === "minutes") return "devices.access.inviteExpiresMinutes";
  if (unit === "hours") return "devices.access.inviteExpiresHours";
  return "devices.access.inviteExpiresDays";
}

function InvitationRow({
  connection,
  invitation,
  nowMs,
}: {
  connection: DaemonConnection;
  invitation: AccessInvitationSummary;
  nowMs: number;
}) {
  const { t } = useTranslation();
  const toast = useToast();
  const label = invitation.targetLabel ?? t("devices.access.inviteeUnnamed");
  const expiry = describeInviteExpiry(Date.parse(invitation.expiresAt) - nowMs);
  const expiryKey = inviteExpiryKey(expiry.unit);
  const handleRevoke = useCallback(() => {
    void connection
      .revokeAccessInvitation(invitation.id)
      .then(() => {
        toast.show(t("devices.access.invitationRevoked"));
        return undefined;
      })
      .catch((cause: unknown) => toast.error(errorMessage(cause)));
  }, [connection, invitation.id, toast, t]);
  const roleLabel = invitation.targetPermissions?.includes("access.manage")
    ? t("devices.access.roleOwner")
    : t("devices.access.roleCollaborator");
  const revokeButton = useMemo(
    () => (
      <Button
        variant="outline"
        size="sm"
        data-testid={`devices-revoke-invitation-${invitation.id}`}
        onClick={handleRevoke}
      >
        {t("devices.access.revoke")}
      </Button>
    ),
    [handleRevoke, invitation.id, t],
  );
  return (
    <SettingsRow
      label={label}
      hint={`${roleLabel} · ${t(expiryKey, { count: expiry.count })}`}
      testID={`devices-invitation-${invitation.id}`}
      right={revokeButton}
    />
  );
}

type ReadyAccessState = Extract<AccessLoadState, { status: "ready" }>;

function AccessControlCard({
  protectedMode,
  manageable,
  managedByEnv,
  busy,
  relayRequiresAuth,
  enableHint,
  onToggle,
  onRequestRelay,
}: {
  protectedMode: boolean;
  manageable: boolean;
  managedByEnv: boolean;
  busy: boolean;
  relayRequiresAuth: boolean;
  enableHint: string;
  onToggle: (next: boolean) => void;
  onRequestRelay: () => void;
}) {
  const { t } = useTranslation();
  const relayButton = useMemo(
    () => (
      <Button
        variant="outline"
        size="sm"
        data-testid="devices-relay-upgrade-action"
        onClick={onRequestRelay}
      >
        {t("devices.access.relayUpgradeAction")}
      </Button>
    ),
    [onRequestRelay, t],
  );
  return (
    <SettingsSection title={t("devices.access.title")}>
      <SettingsCard testID="devices-access-card">
        {manageable ? (
          <SettingsSwitch
            label={t("devices.access.enableLabel")}
            hint={enableHint}
            value={protectedMode}
            disabled={managedByEnv || busy}
            onValueChange={onToggle}
            testID="devices-access-control-row"
          />
        ) : null}
        {manageable && !relayRequiresAuth && !protectedMode ? (
          <SettingsRow
            label={t("devices.access.relayUpgradeLabel")}
            testID="devices-relay-upgrade-row"
            right={relayButton}
          />
        ) : null}
      </SettingsCard>
    </SettingsSection>
  );
}

function AccessSheets({
  sheet,
  impact,
  busy,
  error,
  relayRequiresAuth,
  removePassword,
  connection,
  onConfirmEnable,
  onConfirmDisable,
  onConfirmRelay,
  onClose,
}: {
  sheet: AccessSheet;
  impact: { stays: DaemonSessionSummary[]; disconnects: DaemonSessionSummary[] } | null;
  busy: boolean;
  error: string | null;
  relayRequiresAuth: boolean;
  removePassword: boolean;
  connection: DaemonConnection;
  onConfirmEnable: () => void;
  onConfirmDisable: () => void;
  onConfirmRelay: () => void;
  onClose: () => void;
}) {
  if (!sheet) return null;
  if (sheet.kind === "enable") {
    return (
      <EnableAccessSheet
        impact={impact}
        busy={busy}
        error={error}
        onConfirm={onConfirmEnable}
        onClose={onClose}
      />
    );
  }
  if (sheet.kind === "disable") {
    return (
      <DisableAccessSheet
        relayRequiresAuth={relayRequiresAuth}
        removePassword={removePassword}
        busy={busy}
        error={error}
        onConfirm={onConfirmDisable}
        onClose={onClose}
      />
    );
  }
  if (sheet.kind === "relay") {
    return (
      <RelayUpgradeSheet busy={busy} error={error} onConfirm={onConfirmRelay} onClose={onClose} />
    );
  }
  return <EditProfileSheet connection={connection} account={sheet.account} onClose={onClose} />;
}

function DevicesAccessReady({
  serverId,
  connection,
  state,
  serverInfo,
  manageable,
  onReload,
}: {
  serverId: string;
  connection: DaemonConnection;
  state: ReadyAccessState;
  serverInfo: {
    permissions?: readonly string[];
    passwordConfigured?: boolean;
    passwordManagedByEnv?: boolean;
  } | null;
  manageable: boolean;
  onReload: () => void;
}) {
  const { t } = useTranslation();
  const toast = useToast();
  const [sheet, setSheet] = useState<AccessSheet>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [clients, setClients] = useState<DaemonSessionSummary[] | null>(null);
  const [thisDevicePublicKey, setThisDevicePublicKey] = useState<string | null>(null);
  const [inviteTarget, setInviteTarget] = useState<AccessAccountEntry | null>(null);

  useEffect(() => {
    const timer = window.setInterval(() => setNowMs(Date.now()), 60_000);
    return () => window.clearInterval(timer);
  }, []);

  useEffect(() => {
    let active = true;
    void getAppDeviceKeyStore()
      .peekPublicKeyB64()
      .then((key) => {
        if (active) setThisDevicePublicKey(key);
        return undefined;
      })
      .catch(() => undefined);
    return () => {
      active = false;
    };
  }, []);

  const loadClientsForImpact = useCallback(async () => {
    try {
      const result = await connection.listConnectedClients({ observe: false });
      setClients(result.sessions);
    } catch {
      setClients([]);
    }
  }, [connection]);

  const closeSheet = useCallback(() => {
    setSheet(null);
  }, []);
  const openEnableSheet = useCallback(() => {
    setError(null);
    setClients(null);
    setSheet({ kind: "enable" });
    void loadClientsForImpact();
  }, [loadClientsForImpact]);
  const openDisableSheet = useCallback(() => {
    setError(null);
    setSheet({ kind: "disable" });
  }, []);
  const openRelaySheet = useCallback(() => {
    setError(null);
    setSheet({ kind: "relay" });
  }, []);
  const openEditSheet = useCallback((account: AccessAccountEntry) => {
    setError(null);
    setSheet({ kind: "edit", account });
  }, []);
  const openInviteForAccount = useCallback((account: AccessAccountEntry) => {
    setInviteTarget(account);
  }, []);
  const closeInviteModal = useCallback(() => {
    setInviteTarget(null);
    onReload();
  }, [onReload]);

  const applyPolicy = useCallback(
    async (mode: "open" | "protected", removePassword: boolean) => {
      setBusy(true);
      setError(null);
      try {
        if (removePassword && serverInfo?.passwordConfigured) {
          await connection.setDaemonPassword({ password: null });
        }
        const result = await connection.setAccessPolicy({ mode });
        toast.show(
          result.disconnectedSessionCount > 0
            ? t("devices.access.policyChangedWithDisconnects", {
                count: result.disconnectedSessionCount,
              })
            : t("devices.access.policyChanged"),
        );
        setSheet(null);
        setClients(null);
        onReload();
      } catch (cause) {
        setError(errorMessage(cause));
      } finally {
        setBusy(false);
      }
    },
    [connection, onReload, serverInfo?.passwordConfigured, toast, t],
  );
  const confirmEnable = useCallback(() => {
    void applyPolicy("protected", false);
  }, [applyPolicy]);
  const confirmDisable = useCallback(() => {
    void applyPolicy("open", serverInfo?.passwordConfigured === true);
  }, [applyPolicy, serverInfo?.passwordConfigured]);
  const confirmRelay = useCallback(() => {
    setBusy(true);
    setError(null);
    void connection
      .setAccessPolicy({ relayRequiresAuth: true })
      .then(() => {
        setSheet(null);
        onReload();
        return undefined;
      })
      .catch((cause: unknown) => setError(errorMessage(cause)))
      .finally(() => setBusy(false));
  }, [connection, onReload]);

  const handleToggle = useCallback(
    (next: boolean) => {
      setError(null);
      if (next) openEnableSheet();
      else openDisableSheet();
    },
    [openDisableSheet, openEnableSheet],
  );

  const impact = useMemo(() => {
    if (!clients) return null;
    return {
      stays: clients.filter((session) => session.authMethod !== "unprotected"),
      disconnects: clients.filter((session) => session.authMethod === "unprotected"),
    };
  }, [clients]);

  const yourAccount = useMemo<AccessAccountView>(() => {
    const listed = state.accounts.find((entry) => entry.id === state.currentAccount.id);
    return {
      ...state.currentAccount,
      permissions: state.currentAccount.permissions,
      avatarRevision: listed ? listed.avatarRevision : state.currentAccount.avatarRevision,
      credentials: listed?.credentials ?? [],
    };
  }, [state]);
  const otherAccounts = useMemo(
    () => state.accounts.filter((entry) => entry.id !== state.currentAccount.id && !entry.service),
    [state],
  );

  const inviteTargetAccount = useMemo(() => {
    if (!inviteTarget) return null;
    return {
      id: inviteTarget.id,
      label: inviteTarget.label,
      role: (inviteTarget.permissions?.includes("access.manage") ? "owner" : "collaborator") as
        | "owner"
        | "collaborator",
    };
  }, [inviteTarget]);
  const pendingInvitations = useMemo(() => {
    if (!state.invitations) return [];
    return [...state.invitations]
      .filter((invitation) => Date.parse(invitation.expiresAt) > nowMs)
      .sort((a, b) => Date.parse(a.expiresAt) - Date.parse(b.expiresAt));
  }, [nowMs, state.invitations]);

  const { policy } = state;
  const protectedMode = policy.mode === "protected";
  const managedByEnv = serverInfo?.passwordManagedByEnv === true;
  const enableHint = enableHintFor(t, {
    managedByEnv,
    passwordConfigured: serverInfo?.passwordConfigured === true,
  });

  return (
    <>
      <AccessControlCard
        protectedMode={protectedMode}
        manageable={manageable}
        managedByEnv={managedByEnv}
        busy={busy}
        relayRequiresAuth={policy.relayRequiresAuth}
        enableHint={enableHint}
        onToggle={handleToggle}
        onRequestRelay={openRelaySheet}
      />

      <SettingsSection title={t("devices.access.yourAccountTitle")}>
        <SettingsCard testID="devices-your-account-card">
          <AccountRow
            connection={connection}
            account={yourAccount}
            own
            canManage={manageable}
            nowMs={nowMs}
            thisDevicePublicKey={thisDevicePublicKey}
            onEdit={openEditSheet}
          />
        </SettingsCard>
      </SettingsSection>

      {manageable && (otherAccounts.length > 0 || pendingInvitations.length > 0) ? (
        <SettingsSection title={t("devices.access.sharedTitle")}>
          <SettingsCard testID="devices-shared-access-card">
            {otherAccounts.map((account) => (
              <AccountRow
                key={account.id}
                connection={connection}
                account={account}
                own={false}
                canManage
                nowMs={nowMs}
                thisDevicePublicKey={thisDevicePublicKey}
                onEdit={openEditSheet}
                onAddDevice={openInviteForAccount}
              />
            ))}
            {pendingInvitations.map((invitation) => (
              <InvitationRow
                key={invitation.id}
                connection={connection}
                invitation={invitation}
                nowMs={nowMs}
              />
            ))}
          </SettingsCard>
        </SettingsSection>
      ) : null}

      <AccessSheets
        sheet={sheet}
        impact={impact}
        busy={busy}
        error={error}
        relayRequiresAuth={policy.relayRequiresAuth}
        removePassword={serverInfo?.passwordConfigured === true && !managedByEnv}
        connection={connection}
        onConfirmEnable={confirmEnable}
        onConfirmDisable={confirmDisable}
        onConfirmRelay={confirmRelay}
        onClose={closeSheet}
      />
      <PairOrInviteModal
        serverId={serverId}
        visible={inviteTarget !== null}
        onClose={closeInviteModal}
        targetAccount={inviteTargetAccount}
      />
    </>
  );
}

export function DevicesAccessControlSection({
  serverId,
  serverInfo,
  isOnline,
}: {
  serverId: string;
  serverInfo: {
    features?: {
      daemonAccounts?: boolean;
      daemonPasswordManagement?: boolean;
    };
    permissions?: readonly string[];
    passwordConfigured?: boolean;
    passwordManagedByEnv?: boolean;
  } | null;
  isOnline: boolean;
}) {
  const { t } = useTranslation();
  const connection = useHostRuntimeConnection(serverId);
  const accountsSupported = serverInfo?.features?.daemonAccounts === true;
  const { state, reload } = useDaemonAccess(connection, isOnline && accountsSupported);

  if (!accountsSupported || !connection) return null;
  if (state.status === "loading") {
    if (!isOnline) return null;
    return (
      <SettingsSection title={t("devices.access.title")}>
        <SettingsCard testID="devices-access-card">
          <SettingsRow label={t("devices.access.loading")} testID="devices-access-loading" />
        </SettingsCard>
      </SettingsSection>
    );
  }
  if (state.status === "error") {
    return (
      <SettingsSection title={t("devices.access.title")}>
        <SettingsCard testID="devices-access-card">
          <SettingsRow
            label={t("devices.access.loadError")}
            hint={state.message}
            testID="devices-access-error"
          />
        </SettingsCard>
      </SettingsSection>
    );
  }
  return (
    <DevicesAccessReady
      serverId={serverId}
      connection={connection}
      state={state}
      serverInfo={serverInfo}
      manageable={canManageDaemonAccess(serverInfo?.permissions)}
      onReload={reload}
    />
  );
}
