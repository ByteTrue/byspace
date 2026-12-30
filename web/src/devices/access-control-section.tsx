import { DevicesSheetBack } from "./devices-sheet-back";
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type ChangeEvent,
  type ReactNode,
} from "react";
import { Link, Plus } from "lucide-react";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { Alert, AlertDescription } from "@/ui/alert";
import { Badge } from "@/ui/badge";
import { Button } from "@/ui/button";
import { Input } from "@/ui/input";
import {
  SettingsAddRow,
  SettingsCard,
  SettingsCollapsibleRow,
  SettingsDetailRow,
  SettingsRow,
  SettingsSection,
  SettingsSwitch,
} from "@/components/settings";
import { useToast } from "@/contexts/toast-context";
import type { AccessAccountEntry, DaemonConnection } from "@/daemon/daemon-connection";
import type { DaemonPermission } from "@/protocol/daemon-permissions";
import type { DaemonSessionSummary } from "@/protocol/messages";
import { useHostRuntimeConnection, useHostRuntimeSnapshot } from "@/runtime/host-runtime";
import { getErrorMessage } from "@/protocol/error-utils";
import {
  buildDevicesScreenModel,
  canManageAccess,
  describeInviteExpiry,
  type AccountRole,
  type AccountView,
  type AccessImpact,
  type DevicePresence,
  type DeviceView,
  type InvitationView,
  type LiveClients,
} from "./access-model";
import {
  CHANGE_PASSWORD,
  SET_PASSWORD,
  type DaemonPasswordOperation,
} from "./daemon-password-form-model";
import { DaemonPasswordSheet, type DaemonPasswordServerInfo } from "./daemon-password-sheet";
import {
  formatDurationLabel,
  formatSessionHint,
  formatSessionTitle,
  formatTransportLabel,
} from "./device-display";
import { openEditProfileForm, type ProfileFormError } from "./edit-profile-form";
import { PairDeviceHeaderAction } from "./pair-device-header-action";
import { PairOrInviteModal } from "./pair-or-invite-modal";
import { RelayLatchWarning } from "./relay-latch-warning";
import { useAccessActions, type AccessActions } from "./use-access-actions";
import { useDaemonAccess, type DaemonAccess, type AccessLoadState } from "./use-daemon-access";
import { ConnectedClientsSection } from "./connected-clients-section";
import type { InviteTargetAccount } from "./invite-form-model";

export type AccessServerInfo = DaemonPasswordServerInfo & {
  currentAccount?: { id: string };
  permissions?: readonly DaemonPermission[];
};

export function canManageDaemonAccess(
  permissions: readonly DaemonPermission[] | undefined,
): boolean {
  return canManageAccess(permissions);
}

export function canManageDaemonPassword(
  serverInfo: Pick<AccessServerInfo, "features" | "permissions"> | null,
): boolean {
  if (!serverInfo) return false;
  if (serverInfo.features?.daemonPasswordManagement !== true) return false;
  const permissions = serverInfo.permissions;
  if (!permissions) return true;
  return permissions.includes("daemon.manage") && permissions.includes("access.manage");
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
  const [source, setSource] = useState<{
    revision: string;
    data: string;
    mimeType: string;
  } | null>(null);
  useEffect(() => {
    let active = true;
    if (!account.avatarRevision) {
      setSource(null);
      return undefined;
    }
    const requestedRevision = account.avatarRevision;
    setSource(null);
    const load = async () => {
      try {
        const payload = await connection.getAccessAccountAvatar(account.id);
        if (!active) return;
        if (!payload || payload.avatarRevision !== requestedRevision || !payload.avatar) {
          setSource(null);
          return;
        }
        setSource({
          revision: requestedRevision,
          data: payload.avatar.data,
          mimeType: payload.avatar.mimeType,
        });
      } catch {
        if (active) setSource(null);
      }
    };
    void load();
    return () => {
      active = false;
    };
  }, [account.avatarRevision, account.id, connection]);
  const visible = source && source.revision === account.avatarRevision ? source : null;
  if (visible) {
    return (
      <img
        src={`data:${visible.mimeType};base64,${visible.data}`}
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

function useAccessLiveClients(
  connection: DaemonConnection | null,
  serverInfo: AccessServerInfo | null,
  isOnline: boolean,
  epoch: number,
): LiveClients {
  const canView =
    serverInfo?.permissions === undefined || serverInfo.permissions.includes("access.manage");
  const enabled = isOnline && serverInfo !== null && canView;
  const [remote, setRemote] = useState<LiveClients>({ status: "loading" });

  useEffect(() => {
    if (!enabled || !connection) {
      setRemote({ status: "loading" });
      return undefined;
    }
    let active = true;
    let subscriptionId: string | null = null;
    let changedSeen = false;
    const unsubscribe =
      typeof connection.on === "function"
        ? connection.on("daemon.clients.changed", (message) => {
            if (!active) return;
            if (subscriptionId !== null && message.payload.subscriptionId !== subscriptionId) {
              return;
            }
            if (!Array.isArray(message.payload.sessions)) return;
            changedSeen = true;
            setRemote({ status: "ready", sessions: message.payload.sessions });
          })
        : () => undefined;
    const load = async () => {
      try {
        const payload = await connection.listConnectedClients({ observe: true });
        if (!active || !payload) return;
        subscriptionId = payload.subscriptionId ?? null;
        if (!changedSeen && Array.isArray(payload.sessions)) {
          setRemote({ status: "ready", sessions: payload.sessions });
        }
      } catch (error: unknown) {
        if (active) setRemote({ status: "error", message: getErrorMessage(error) });
      }
    };
    void load();
    return () => {
      active = false;
      if (typeof unsubscribe === "function") unsubscribe();
      if (typeof connection.listConnectedClients === "function") {
        void Promise.resolve()
          .then(() => connection.listConnectedClients({ observe: false }))
          .catch(() => undefined);
      }
    };
  }, [connection, enabled, epoch]);

  if (serverInfo === null) return { status: "loading" };
  if (!canView) return { status: "unavailable", reason: "forbidden" };
  if (!isOnline) return { status: "loading" };
  return remote;
}

function dotClass(presence: DevicePresence): string {
  if (presence === "online") return "size-1.5 shrink-0 rounded-full bg-status-success";
  if (presence === "offline") return "size-1.5 shrink-0 rounded-full bg-muted-foreground/40";
  return "size-1.5 shrink-0 rounded-full bg-transparent";
}

function roleLabel(role: AccountRole, t: TFunction): string {
  return role === "owner" ? t("devices.access.roleOwner") : t("devices.access.roleCollaborator");
}

function RoleBadge({ role }: { role: AccountRole }) {
  const { t } = useTranslation();
  return <Badge variant="secondary">{roleLabel(role, t)}</Badge>;
}

function accountSummary(account: AccountView, t: TFunction): string {
  const count =
    account.devices.length === 0
      ? t("devices.access.deviceCountNone")
      : t("devices.access.deviceCount", { count: account.devices.length });
  return account.onlineCount > 0 ? `${count} · ${t("devices.access.online")}` : count;
}

function inviteExpiryKey(unit: "minutes" | "hours" | "days"): string {
  if (unit === "minutes") return "devices.access.inviteExpiresMinutes";
  if (unit === "hours") return "devices.access.inviteExpiresHours";
  return "devices.access.inviteExpiresDays";
}

function DeviceRow({
  device,
  nowMs,
  onRevoke,
}: {
  device: DeviceView;
  nowMs: number;
  onRevoke: (device: DeviceView) => void;
}) {
  const { t } = useTranslation();
  const handleRevoke = useCallback(() => onRevoke(device), [device, onRevoke]);
  const leading = useMemo(
    () => <span className={dotClass(device.presence)} aria-hidden="true" />,
    [device.presence],
  );
  let status: string | null;
  if (device.isThisDevice) {
    status = t("devices.connected.thisDevice");
  } else if (device.presence === "online") {
    status = t("devices.access.online");
  } else {
    status = formatDurationLabel(device.lastUsedAt, nowMs, t);
  }
  const trailing = useMemo(
    () => (
      <div className="flex items-center gap-2">
        {status ? <span className="text-xs text-muted-foreground">{status}</span> : null}
        {device.canRevoke ? (
          <Button
            variant="outline"
            size="sm"
            data-testid={`devices-revoke-device-${device.credentialId}`}
            onClick={handleRevoke}
          >
            {t("devices.access.revoke")}
          </Button>
        ) : null}
      </div>
    ),
    [device.canRevoke, device.credentialId, handleRevoke, status, t],
  );
  return (
    <SettingsRow
      label={device.label || t("devices.kind.client")}
      leading={leading}
      testID={`devices-device-${device.credentialId}`}
      right={trailing}
    />
  );
}

function InvitationRow({
  invitation,
  onRevoke,
}: {
  invitation: InvitationView;
  onRevoke: (invitation: InvitationView, name: string) => void;
}) {
  const { t } = useTranslation();
  const name = invitation.label ?? t("devices.access.inviteeUnnamed");
  const expiry = describeInviteExpiry(invitation.expiresInMs);
  const handleRevoke = useCallback(() => onRevoke(invitation, name), [invitation, name, onRevoke]);
  const roleBadge = useMemo(() => <RoleBadge role={invitation.role} />, [invitation.role]);
  const leading = useMemo(
    () => <Link className="size-4 text-muted-foreground" aria-hidden="true" />,
    [],
  );
  const right = useMemo(
    () =>
      invitation.canRevoke ? (
        <Button
          variant="outline"
          size="sm"
          data-testid={`devices-revoke-invitation-${invitation.id}`}
          onClick={handleRevoke}
        >
          {t("devices.access.revoke")}
        </Button>
      ) : undefined,
    [handleRevoke, invitation.canRevoke, invitation.id, t],
  );
  return (
    <SettingsRow
      label={name}
      labelAccessory={roleBadge}
      hint={t(inviteExpiryKey(expiry.unit), { count: expiry.count })}
      leading={leading}
      testID={`devices-invitation-${invitation.id}`}
      right={right}
    />
  );
}

function AccountRow({
  connection,
  account,
  own,
  nowMs,
  onEdit,
  onAddDevice,
  onRevokeDevice,
  onRevokeAccount,
}: {
  connection: DaemonConnection;
  account: AccountView;
  own: boolean;
  nowMs: number;
  onEdit?: () => void;
  onAddDevice?: (account: AccountView) => void;
  onRevokeDevice: (device: DeviceView) => void;
  onRevokeAccount: (account: AccountView) => void;
}) {
  const { t } = useTranslation();
  const handleAddDevice = useCallback(() => onAddDevice?.(account), [account, onAddDevice]);
  const handleRevokeAccount = useCallback(
    () => onRevokeAccount(account),
    [account, onRevokeAccount],
  );
  const avatar = useMemo(
    () => <AccountAvatar connection={connection} account={account} />,
    [account, connection],
  );
  const roleBadge = useMemo(() => <RoleBadge role={account.role} />, [account.role]);
  const deviceRows = useMemo(
    () =>
      account.devices.map((device) => (
        <DeviceRow
          key={device.credentialId}
          device={device}
          nowMs={nowMs}
          onRevoke={onRevokeDevice}
        />
      )),
    [account.devices, nowMs, onRevokeDevice],
  );
  const showAddDevice = onAddDevice !== undefined && account.canAddDevice;
  const showRevokeAccount = account.canRevokeAccount;
  return (
    <SettingsCollapsibleRow
      label={account.label}
      labelAccessory={roleBadge}
      leading={avatar}
      summary={accountSummary(account, t)}
      defaultExpanded={own}
      testID={`devices-account-${account.id}`}
    >
      {deviceRows}
      {account.devices.length === 0 ? (
        <SettingsRow label={t("devices.access.deviceCountNone")} />
      ) : null}
      {own && onEdit ? (
        <SettingsRow label={t("devices.access.actions")} testID="devices-account-actions-self">
          <Button variant="outline" size="sm" data-testid="devices-edit-profile" onClick={onEdit}>
            {t("devices.access.editProfile")}
          </Button>
        </SettingsRow>
      ) : null}
      {showAddDevice ? (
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
            <Plus data-icon="inline-start" />
            {t("devices.access.addDevice")}
          </Button>
        </SettingsRow>
      ) : null}
      {showRevokeAccount ? (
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
    </SettingsCollapsibleRow>
  );
}

function YourAccountSection({
  connection,
  pairingHost,
  account,
  nowMs,
  onEditProfile,
  onRevokeDevice,
  onRevokeAccount,
}: {
  connection: DaemonConnection;
  pairingHost?: string;
  account: AccountView;
  nowMs: number;
  onEditProfile: () => void;
  onRevokeDevice: (device: DeviceView) => void;
  onRevokeAccount: (account: AccountView) => void;
}) {
  const { t } = useTranslation();
  return (
    <SettingsSection title={t("devices.access.yourAccountTitle")}>
      <SettingsCard testID="devices-your-account-card">
        <AccountRow
          connection={connection}
          account={account}
          own
          nowMs={nowMs}
          onEdit={onEditProfile}
          onRevokeDevice={onRevokeDevice}
          onRevokeAccount={onRevokeAccount}
        />
        {pairingHost ? <PairDeviceHeaderAction row serverId={pairingHost} /> : null}
      </SettingsCard>
    </SettingsSection>
  );
}

function SharedAccessSection({
  connection,
  onInvite,
  accounts,
  invitations,
  nowMs,
  onAddDevice,
  onRevokeDevice,
  onRevokeAccount,
  onRevokeInvitation,
}: {
  connection: DaemonConnection;
  onInvite: () => void;
  accounts: readonly AccountView[];
  invitations: readonly InvitationView[];
  nowMs: number;
  onAddDevice: (account: AccountView) => void;
  onRevokeDevice: (device: DeviceView) => void;
  onRevokeAccount: (account: AccountView) => void;
  onRevokeInvitation: (invitation: InvitationView, name: string) => void;
}) {
  const { t } = useTranslation();

  return (
    <SettingsSection title={t("devices.access.sharedTitle")}>
      <SettingsCard testID="devices-shared-access-card">
        {accounts.map((account) => (
          <AccountRow
            key={account.id}
            connection={connection}
            account={account}
            own={false}
            nowMs={nowMs}
            onAddDevice={onAddDevice}
            onRevokeDevice={onRevokeDevice}
            onRevokeAccount={onRevokeAccount}
          />
        ))}
        {invitations.map((invitation) => (
          <InvitationRow
            key={invitation.id}
            invitation={invitation}
            onRevoke={onRevokeInvitation}
          />
        ))}
        <Button
          variant="ghost"
          id="devices-pair-or-invite"
          data-testid="devices-pair-button"
          className="h-auto w-full justify-start px-4 py-3 font-normal"
          onClick={onInvite}
        >
          <Plus data-icon="inline-start" />
          {t("devices.invite.title")}
        </Button>
      </SettingsCard>
    </SettingsSection>
  );
}

function OtherConnectionRow({ session }: { session: DaemonSessionSummary }) {
  const { t } = useTranslation();
  const leading = useMemo(
    () => (
      <span
        className={
          session.socketCount === 0
            ? "size-1.5 shrink-0 rounded-full bg-status-warning"
            : "size-1.5 shrink-0 rounded-full bg-status-success"
        }
        aria-hidden="true"
      />
    ),
    [session.socketCount],
  );
  return (
    <SettingsRow
      label={formatSessionTitle(session, t)}
      hint={formatSessionHint(session, null, t)}
      leading={leading}
      testID={`devices-other-connection-${session.sessionId}`}
    />
  );
}

function OtherConnectionsSection({ sessions }: { sessions: readonly DaemonSessionSummary[] }) {
  const { t } = useTranslation();
  const rows = useMemo(
    () =>
      sessions.map((session) => <OtherConnectionRow key={session.sessionId} session={session} />),
    [sessions],
  );
  if (sessions.length === 0) return null;
  return (
    <SettingsSection title={t("devices.access.otherConnectionsTitle")}>
      <SettingsCard testID="devices-other-connections-card">{rows}</SettingsCard>
    </SettingsSection>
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

const IMPACT_CHANGES = {
  enable: {
    title: "devices.accessImpact.enableTitle",
    intro: "devices.accessImpact.enableIntro",
    confirm: "devices.accessImpact.enableConfirm",
    confirming: "devices.accessImpact.enabling",
    testID: "enable-access-control",
  },
  relayInvites: {
    title: "devices.accessImpact.relayTitle",
    intro: "devices.accessImpact.relayIntro",
    confirm: "devices.accessImpact.relayConfirm",
    confirming: "devices.accessImpact.relayConfirming",
    testID: "require-relay-invites",
  },
} as const;

function ImpactSessionRow({ session }: { session: DaemonSessionSummary }) {
  const { t } = useTranslation();
  const title = formatSessionTitle(session, t);
  const thisDevice = t("devices.connected.thisDevice");
  const hint =
    session.isCurrentSession && title !== thisDevice
      ? thisDevice
      : formatTransportLabel(session.transport, null, t);
  const leading = useMemo(
    () => <span className="size-1.5 shrink-0 rounded-full bg-status-success" />,
    [],
  );
  return (
    <SettingsRow
      label={title}
      hint={hint}
      leading={leading}
      testID={`access-impact-session-${session.sessionId}`}
    />
  );
}

function ImpactSessionGroup({
  title,
  sessions,
  testID,
}: {
  title: string;
  sessions: readonly DaemonSessionSummary[];
  testID: string;
}) {
  const rows = useMemo(
    () => sessions.map((session) => <ImpactSessionRow key={session.sessionId} session={session} />),
    [sessions],
  );
  if (sessions.length === 0) return null;
  return (
    <SettingsSection title={title} flush>
      <SettingsCard testID={testID}>{rows}</SettingsCard>
    </SettingsSection>
  );
}

type ImpactOutcome =
  | { status: "done" }
  | { status: "busy" }
  | { status: "failed"; message: string };

function AccessImpactSheetOpen({
  change,
  impact,
  warning,
  onConfirm,
  onClose,
}: {
  change: keyof typeof IMPACT_CHANGES;
  impact: AccessImpact;
  warning?: ReactNode;
  onConfirm: () => Promise<ImpactOutcome>;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const copy = IMPACT_CHANGES[change];
  const header = useMemo<SheetHeader>(() => ({ title: t(copy.title) }), [copy.title, t]);
  const handleClose = useCallback(() => {
    if (!busy) onClose();
  }, [busy, onClose]);
  const handleConfirm = useCallback(async () => {
    setBusy(true);
    setError(null);
    const outcome = await onConfirm();
    if (outcome.status === "done") {
      onClose();
      return;
    }
    setError(outcome.status === "busy" ? t("devices.access.changeError") : outcome.message);
    setBusy(false);
  }, [onClose, onConfirm, t]);
  const handleConfirmClick = useCallback(() => {
    void handleConfirm();
  }, [handleConfirm]);

  let clientsContent: ReactNode;
  if (impact.clientsStatus === "ready") {
    clientsContent = (
      <>
        <ImpactSessionGroup
          title={t("devices.accessImpact.staysConnected")}
          sessions={impact.staysConnected}
          testID={`${copy.testID}-stays`}
        />
        <ImpactSessionGroup
          title={t("devices.accessImpact.disconnects")}
          sessions={impact.disconnects}
          testID={`${copy.testID}-disconnects`}
        />
      </>
    );
  } else {
    clientsContent = (
      <span
        className="text-sm text-muted-foreground"
        data-testid={`${copy.testID}-clients-pending`}
      >
        {t(
          impact.clientsStatus === "loading"
            ? "devices.accessImpact.clientsLoading"
            : "devices.accessImpact.clientsUnavailable",
        )}
      </span>
    );
  }

  return (
    <AdaptiveModalSheet
      visible
      onClose={handleClose}
      dismissable={!busy}
      header={header}
      testID={`${copy.testID}-sheet`}
      desktopMaxWidth={440}
    >
      <DevicesSheetBack onClose={handleClose} />
      <span className="text-sm text-muted-foreground">{t(copy.intro)}</span>
      {warning}
      {clientsContent}
      {error ? (
        <Alert variant="destructive" data-testid={`${copy.testID}-error`}>
          <AlertDescription>{error}</AlertDescription>
        </Alert>
      ) : null}
      <SheetActions
        busy={busy}
        confirmLabel={t(copy.confirm)}
        busyLabel={t(copy.confirming)}
        confirmTestID={`${copy.testID}-confirm`}
        cancelTestID={`${copy.testID}-cancel`}
        onCancel={handleClose}
        onConfirm={handleConfirmClick}
      />
    </AdaptiveModalSheet>
  );
}

function AccessImpactSheet(props: {
  visible: boolean;
  change: keyof typeof IMPACT_CHANGES;
  impact: AccessImpact;
  warning?: ReactNode;
  onConfirm: () => Promise<ImpactOutcome>;
  onClose: () => void;
}) {
  if (!props.visible) return null;
  return <AccessImpactSheetOpen {...props} />;
}

function profileErrorText(error: ProfileFormError, t: (key: string) => string): string {
  return "message" in error ? error.message : t("devices.access.avatarTooLarge");
}

function ProfileAvatarPreview({
  accountId,
  label,
  previewUri,
}: {
  accountId: string;
  label: string;
  previewUri: string | null;
}) {
  if (previewUri) {
    return (
      <img
        src={previewUri}
        alt=""
        className="size-8 rounded-full object-cover"
        data-testid={`devices-account-avatar-${accountId}`}
      />
    );
  }
  return (
    <span
      className="flex size-8 items-center justify-center rounded-full bg-muted text-xs font-medium text-muted-foreground"
      data-testid={`devices-account-avatar-fallback-${accountId}`}
    >
      {label.trim().slice(0, 1).toUpperCase() || "?"}
    </span>
  );
}

function EditProfileSheet({
  connection,
  account,
  onClose,
}: {
  connection: DaemonConnection;
  account: Pick<AccessAccountEntry, "id" | "label" | "avatarRevision">;
  onClose: () => void;
}): ReactNode {
  const { t } = useTranslation();
  const toast = useToast();
  const fileRef = useRef<HTMLInputElement | null>(null);
  const [form] = useState(() =>
    openEditProfileForm({
      label: account.label,
      avatarRevision: account.avatarRevision,
      currentAvatarUri: null,
    }),
  );
  const state = useSyncExternalStore(form.subscribe, form.getState, form.getState);
  const [busy, setBusy] = useState(false);
  const [currentAvatarUri, setCurrentAvatarUri] = useState<string | null>(null);
  const header = useMemo<SheetHeader>(() => ({ title: t("devices.access.editProfile") }), [t]);

  useEffect(() => {
    let active = true;
    if (!account.avatarRevision) {
      setCurrentAvatarUri(null);
      return undefined;
    }
    const requestedRevision = account.avatarRevision;
    const load = async () => {
      try {
        const payload = await connection.getAccessAccountAvatar(account.id);
        if (!active || !payload) return;
        if (payload.avatarRevision === requestedRevision && payload.avatar?.data) {
          setCurrentAvatarUri(`data:${payload.avatar.mimeType};base64,${payload.avatar.data}`);
        }
      } catch {
        // Keep the initials fallback.
      }
    };
    void load();
    return () => {
      active = false;
    };
  }, [account.avatarRevision, account.id, connection]);

  const handleNameChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => form.setName(event.target.value),
    [form],
  );
  const chooseAvatar = useCallback(() => {
    fileRef.current?.click();
  }, []);
  const handleFileChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      const file = event.target.files?.[0];
      event.target.value = "";
      if (!file) return;
      void form.chooseImage(async () => ({
        mimeType: file.type || "image/png",
        async readBytes() {
          return new Uint8Array(await file.arrayBuffer());
        },
      }));
    },
    [form],
  );
  const removeAvatar = useCallback(() => {
    form.useInitials();
  }, [form]);
  const save = useCallback(() => {
    if (busy || !state.canSubmit) return;
    setBusy(true);
    void form
      .save({
        updateAccessAccount: (input) => connection.updateAccessAccount(input),
        setAccessAccountAvatar: (input) => connection.setAccessAccountAvatar(input),
      })
      .then((saved) => {
        if (!saved) return undefined;
        toast.show(t("devices.access.profileSaved"));
        onClose();
        return undefined;
      })
      .finally(() => setBusy(false));
  }, [busy, connection, form, onClose, state.canSubmit, t, toast]);

  let previewUri = state.previewUri;
  if (!previewUri && account.avatarRevision && state.canUseInitials) {
    previewUri = currentAvatarUri;
  }
  const displayLabel = state.name.trim() || account.label;
  const nameError = state.error?.scope === "name" ? profileErrorText(state.error, t) : null;
  const avatarError = state.error?.scope === "avatar" ? profileErrorText(state.error, t) : null;

  return (
    <AdaptiveModalSheet
      visible
      onClose={onClose}
      header={header}
      testID="devices-profile-sheet"
      desktopMaxWidth={420}
    >
      <div className="flex flex-col gap-3">
        <div className="flex items-center gap-3">
          <ProfileAvatarPreview
            accountId={account.id}
            label={displayLabel}
            previewUri={previewUri}
          />
          <input
            ref={fileRef}
            type="file"
            accept="image/png,image/jpeg,image/gif,image/webp,image/x-icon"
            className="hidden"
            data-testid="devices-profile-avatar-input"
            onChange={handleFileChange}
          />
          <Button
            variant="outline"
            size="sm"
            disabled={busy}
            data-testid="devices-profile-choose-avatar"
            onClick={chooseAvatar}
          >
            {t("devices.access.changeAvatar")}
          </Button>
          {state.canUseInitials ? (
            <Button
              variant="outline"
              size="sm"
              disabled={busy}
              data-testid="devices-profile-remove-avatar"
              onClick={removeAvatar}
            >
              {t("devices.access.removeAvatar")}
            </Button>
          ) : null}
        </div>
        {avatarError ? (
          <Alert variant="destructive">
            <AlertDescription>{avatarError}</AlertDescription>
          </Alert>
        ) : null}
        <label className="text-sm font-medium" htmlFor="devices-profile-label">
          {t("devices.access.profileName")}
        </label>
        <Input
          id="devices-profile-label"
          data-testid="devices-profile-label"
          value={state.name}
          onChange={handleNameChange}
          disabled={busy}
        />
        {nameError ? (
          <Alert variant="destructive">
            <AlertDescription>{nameError}</AlertDescription>
          </Alert>
        ) : null}
        <div className="flex justify-end gap-2">
          <Button
            variant="secondary"
            disabled={busy}
            data-testid="devices-profile-cancel"
            onClick={onClose}
          >
            {t("common.actions.cancel")}
          </Button>
          <Button
            disabled={busy || !state.canSubmit}
            data-testid="devices-profile-save"
            onClick={save}
          >
            {t("common.actions.save")}
          </Button>
        </div>
      </div>
    </AdaptiveModalSheet>
  );
}

function AccessLoadRow({
  state,
  reload,
  offline,
}: {
  state: AccessLoadState;
  reload: () => void;
  offline: boolean;
}) {
  const { t } = useTranslation();
  return (
    <SettingsSection title={t("devices.access.title")}>
      <SettingsCard testID="devices-access-card">
        {state.status === "error" ? (
          <SettingsRow
            label={t("devices.access.loadError")}
            error={state.message}
            onPress={reload}
            hint={t("common.actions.retry")}
            testID="devices-access-error"
          />
        ) : (
          <SettingsRow
            label={offline ? t("workspace.terminal.hostDisconnected") : t("devices.access.loading")}
            testID="devices-access-loading"
          />
        )}
      </SettingsCard>
    </SettingsSection>
  );
}

function PasswordRow({
  serverInfo,
  setPasswordSheetMode,
}: {
  serverInfo: AccessServerInfo | null;
  setPasswordSheetMode: (mode: DaemonPasswordOperation["mode"] | null) => void;
}) {
  const { t } = useTranslation();
  const passwordConfigured = serverInfo?.passwordConfigured === true;
  const passwordManagedByEnv = serverInfo?.passwordManagedByEnv === true;
  const handleOpen = useCallback(
    () => setPasswordSheetMode(passwordConfigured ? "change" : "set"),
    [passwordConfigured, setPasswordSheetMode],
  );
  if (!canManageDaemonPassword(serverInfo)) return null;
  let summary: string;
  if (passwordManagedByEnv) {
    summary = t("devices.access.passwordEnvSummary");
  } else if (passwordConfigured) {
    summary = t("devices.access.passwordSetSummary");
  } else {
    summary = t("devices.access.passwordNotSetSummary");
  }
  return (
    <SettingsDetailRow
      label={t("devices.access.passwordLabel")}
      value={summary}
      disabled={passwordManagedByEnv}
      onPress={handleOpen}
      testID="devices-password-row"
    />
  );
}

function RelayUpgradeRow({ onRequest }: { onRequest: () => void }) {
  const { t } = useTranslation();
  const action = useMemo(
    () => (
      <Button
        variant="outline"
        size="sm"
        data-testid="devices-relay-upgrade-action"
        onClick={onRequest}
      >
        {t("devices.access.relayUpgradeAction")}
      </Button>
    ),
    [onRequest, t],
  );
  return (
    <SettingsRow
      label={t("devices.access.relayUpgradeLabel")}
      testID="devices-relay-upgrade-row"
      right={action}
    />
  );
}

type LoadedModel = Exclude<
  NonNullable<ReturnType<typeof buildDevicesScreenModel>>,
  { mode: "legacy" }
>;
type OwnerModel = Extract<LoadedModel, { mode: "owner_open" | "owner_protected" }>;

type EditingAccount = Pick<AccessAccountEntry, "id" | "label" | "avatarRevision"> & {
  service?: boolean;
};

function resolveEditingAccount(
  accessState: AccessLoadState,
  editingAccountId: string | null,
  model: LoadedModel,
): EditingAccount | null {
  if (editingAccountId === null) return null;
  if (accessState.status === "ready") {
    const found = accessState.accounts.find((entry) => entry.id === editingAccountId);
    if (found) return found;
  }
  const own = model.yourAccount;
  if (!own || own.id !== editingAccountId) return null;
  return { id: own.id, label: own.label, avatarRevision: own.avatarRevision };
}

function passwordOperationFor(
  mode: DaemonPasswordOperation["mode"] | null,
  disableOperation: DaemonPasswordOperation,
): DaemonPasswordOperation {
  if (mode === "disableAccessControl") return disableOperation;
  if (mode === "change") return CHANGE_PASSWORD;
  return SET_PASSWORD;
}

function OwnerAccessView({
  serverId,
  serverInfo,
  connection,
  model,
  nowMs,
  actions,
  editingAccount,
  onCloseEdit,
  onEditOwn,
  onRevokeDevice,
  onRevokeAccount,
  onRevokeInvitation,
  onAddDevice,
  onInvite,
  sheet,
  onToggle,
  onOpenRelay,
  onCloseSheet,
  passwordSheetMode,
  setPasswordSheetMode,
  disableWithPassword,
  relayWarning,
  onClosePasswordSheet,
}: {
  serverId: string;
  serverInfo: AccessServerInfo | null;
  connection: DaemonConnection;
  model: OwnerModel;
  nowMs: number;
  actions: AccessActions;
  editingAccount: EditingAccount | null;
  onCloseEdit: () => void;
  onEditOwn: () => void;
  onRevokeDevice: (device: DeviceView) => void;
  onRevokeAccount: (account: AccountView) => void;
  onRevokeInvitation: (invitation: InvitationView, name: string) => void;
  onAddDevice: (account: AccountView) => void;
  onInvite: () => void;
  sheet: keyof typeof IMPACT_CHANGES | null;
  onToggle: (next: boolean) => void;
  onOpenRelay: () => void;
  onCloseSheet: () => void;
  passwordSheetMode: DaemonPasswordOperation["mode"] | null;
  setPasswordSheetMode: (mode: DaemonPasswordOperation["mode"] | null) => void;
  disableWithPassword: DaemonPasswordOperation;
  relayWarning: ReactNode;
  onClosePasswordSheet: () => void;
}) {
  const { t } = useTranslation();
  const managedByEnv = serverInfo?.passwordManagedByEnv === true;
  const passwordConfigured = serverInfo?.passwordConfigured === true;
  const protectedMode = model.mode === "owner_protected";
  const enableHint = enableHintFor(t, { managedByEnv, passwordConfigured });
  const passwordOperation = passwordOperationFor(passwordSheetMode, disableWithPassword);
  return (
    <>
      <SettingsSection title={t("devices.access.title")}>
        <SettingsCard testID="devices-access-card">
          <SettingsSwitch
            label={t("devices.access.enableLabel")}
            hint={enableHint}
            value={protectedMode}
            disabled={managedByEnv}
            onValueChange={onToggle}
            testID="devices-access-control-row"
          />
          {model.mode === "owner_open" && model.relayUpgradeImpact ? (
            <RelayUpgradeRow onRequest={onOpenRelay} />
          ) : null}
          <PasswordRow serverInfo={serverInfo} setPasswordSheetMode={setPasswordSheetMode} />
        </SettingsCard>
      </SettingsSection>

      {model.yourAccount ? (
        <YourAccountSection
          pairingHost={serverId}
          connection={connection}
          account={model.yourAccount}
          nowMs={nowMs}
          onEditProfile={onEditOwn}
          onRevokeDevice={onRevokeDevice}
          onRevokeAccount={onRevokeAccount}
        />
      ) : null}

      <SharedAccessSection
        onInvite={onInvite}
        connection={connection}
        accounts={model.sharedAccounts}
        invitations={model.pendingInvitations}
        nowMs={nowMs}
        onAddDevice={onAddDevice}
        onRevokeDevice={onRevokeDevice}
        onRevokeAccount={onRevokeAccount}
        onRevokeInvitation={onRevokeInvitation}
      />

      {model.otherConnections !== null ? (
        <OtherConnectionsSection sessions={model.otherConnections} />
      ) : (
        <ConnectedClientsSection serverId={serverId} />
      )}

      {!model.yourAccount && (
        <SettingsCard>
          <PairDeviceHeaderAction row serverId={serverId} />
        </SettingsCard>
      )}

      {editingAccount ? (
        <EditProfileSheet connection={connection} account={editingAccount} onClose={onCloseEdit} />
      ) : null}

      {model.mode === "owner_open" ? (
        <AccessImpactSheet
          change="enable"
          visible={sheet === "enable"}
          impact={model.enableImpact}
          warning={relayWarning}
          onConfirm={actions.enableAccessControl}
          onClose={onCloseSheet}
        />
      ) : null}
      {model.mode === "owner_open" && model.relayUpgradeImpact ? (
        <AccessImpactSheet
          change="relayInvites"
          visible={sheet === "relayInvites"}
          impact={model.relayUpgradeImpact}
          onConfirm={actions.requireRelayInvites}
          onClose={onCloseSheet}
        />
      ) : null}

      <DaemonPasswordSheet
        serverId={serverId}
        visible={passwordSheetMode !== null}
        serverInfo={serverInfo}
        operation={passwordOperation}
        onClose={onClosePasswordSheet}
      />
    </>
  );
}

function CollaboratorAccessView({
  connection,
  account,
  nowMs,
  actions,
  editingAccount,
  onCloseEdit,
  onEditOwn,
}: {
  connection: DaemonConnection;
  account: AccountView;
  nowMs: number;
  actions: AccessActions;
  editingAccount: EditingAccount | null;
  onCloseEdit: () => void;
  onEditOwn: () => void;
}) {
  const handleRevokeDevice = useCallback(
    (device: DeviceView) => {
      void actions.revokeDevice(device);
    },
    [actions],
  );
  const handleRevokeAccount = useCallback(
    (target: AccountView) => {
      void actions.revokeAccount(target);
    },
    [actions],
  );
  return (
    <>
      <YourAccountSection
        connection={connection}
        account={account}
        nowMs={nowMs}
        onEditProfile={onEditOwn}
        onRevokeDevice={handleRevokeDevice}
        onRevokeAccount={handleRevokeAccount}
      />
      {editingAccount ? (
        <EditProfileSheet connection={connection} account={editingAccount} onClose={onCloseEdit} />
      ) : null}
    </>
  );
}

function DevicesAccessContent({
  onInvite,
  serverId,
  serverInfo,
  connection,
  access,
  actions,
  model,
  nowMs,
}: {
  onInvite: (target: InviteTargetAccount | null) => void;
  serverId: string;
  serverInfo: AccessServerInfo | null;
  connection: DaemonConnection;
  access: DaemonAccess;
  actions: AccessActions;
  model: LoadedModel;
  nowMs: number;
}) {
  const [sheet, setSheet] = useState<keyof typeof IMPACT_CHANGES | null>(null);
  const [passwordSheetMode, setPasswordSheetMode] = useState<
    DaemonPasswordOperation["mode"] | null
  >(null);

  const [editingAccountId, setEditingAccountId] = useState<string | null>(null);
  const passwordConfigured = serverInfo?.passwordConfigured === true;
  const disableWithPassword = useMemo<DaemonPasswordOperation>(
    () => ({
      mode: "disableAccessControl",
      disableAccessControl: actions.disableAccessControlRemovingPassword,
    }),
    [actions.disableAccessControlRemovingPassword],
  );
  const relayRequiresAuth =
    access.state.status === "ready" ? access.state.policy.relayRequiresAuth : false;
  const relayWarning = useMemo(
    () => <RelayLatchWarning serverId={serverId} relayRequiresAuth={relayRequiresAuth} />,
    [relayRequiresAuth, serverId],
  );
  const editingAccount = useMemo(
    () => resolveEditingAccount(access.state, editingAccountId, model),
    [access.state, editingAccountId, model],
  );
  const closeSheet = useCallback(() => setSheet(null), []);
  const closePasswordSheet = useCallback(() => setPasswordSheetMode(null), []);
  const openRelaySheet = useCallback(() => setSheet("relayInvites"), []);
  const handleToggle = useCallback(
    (next: boolean) => {
      if (next) {
        setSheet("enable");
      } else if (passwordConfigured) {
        setPasswordSheetMode("disableAccessControl");
      } else {
        void actions.disableAccessControl({
          relayRequiresAuth: model.mode === "owner_protected" && model.relayRequiresAuth,
        });
      }
    },
    [actions, model, passwordConfigured],
  );
  const handleRevokeDevice = useCallback(
    (device: DeviceView) => {
      void actions.revokeDevice(device);
    },
    [actions],
  );
  const handleRevokeAccount = useCallback(
    (account: AccountView) => {
      void actions.revokeAccount(account);
    },
    [actions],
  );
  const handleRevokeInvitation = useCallback(
    (invitation: InvitationView, name: string) => {
      void actions.revokeInvitation(invitation, name);
    },
    [actions],
  );
  const handleAddDevice = useCallback(
    (account: AccountView) =>
      onInvite({ id: account.id, label: account.label, role: account.role }),
    [onInvite],
  );
  const handleInvite = useCallback(() => onInvite(null), [onInvite]);
  const handleEditOwn = useCallback(() => {
    const id =
      model.mode === "collaborator" ? model.yourAccount.id : (model.yourAccount?.id ?? null);
    if (id) setEditingAccountId(id);
  }, [model]);
  const handleCloseEdit = useCallback(() => setEditingAccountId(null), []);

  if (model.mode === "collaborator") {
    return (
      <CollaboratorAccessView
        connection={connection}
        account={model.yourAccount}
        nowMs={nowMs}
        actions={actions}
        editingAccount={editingAccount}
        onCloseEdit={handleCloseEdit}
        onEditOwn={handleEditOwn}
      />
    );
  }

  return (
    <OwnerAccessView
      serverId={serverId}
      serverInfo={serverInfo}
      connection={connection}
      model={model}
      nowMs={nowMs}
      actions={actions}
      editingAccount={editingAccount}
      onCloseEdit={handleCloseEdit}
      onEditOwn={handleEditOwn}
      onRevokeDevice={handleRevokeDevice}
      onRevokeAccount={handleRevokeAccount}
      onRevokeInvitation={handleRevokeInvitation}
      onAddDevice={handleAddDevice}
      onInvite={handleInvite}
      sheet={sheet}
      onToggle={handleToggle}
      onOpenRelay={openRelaySheet}
      onCloseSheet={closeSheet}
      passwordSheetMode={passwordSheetMode}
      setPasswordSheetMode={setPasswordSheetMode}
      disableWithPassword={disableWithPassword}
      relayWarning={relayWarning}
      onClosePasswordSheet={closePasswordSheet}
    />
  );
}

function useInvitation(model: LoadedModel | null, state: AccessLoadState) {
  // undefined closes the sheet, null opens the audience picker, an account targets Add device.
  const [invite, setInvite] = useState<InviteTargetAccount | null | undefined>(undefined);
  const opener = useRef<HTMLElement | null>(null);
  const openInvite = useCallback((target: InviteTargetAccount | null) => {
    opener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    setInvite(target);
  }, []);
  const restoreFocus = useRef(false);
  const closeInvite = useCallback(() => {
    restoreFocus.current = true;
    setInvite(undefined);
  }, []);
  useEffect(() => {
    if (!restoreFocus.current || invite !== undefined || !model) return;
    // Wait until the drawer releases its focus trap. Reconnect can replace the original opener.
    const button =
      opener.current?.isConnected && opener.current !== document.body
        ? opener.current
        : document.getElementById("devices-pair-or-invite");
    const timer = window.setTimeout(() => {
      restoreFocus.current = false;
      button?.focus();
    }, 0);
    return () => window.clearTimeout(timer);
  }, [model, invite]);
  const owner = model && model.mode !== "collaborator" ? model : null;
  const invalid =
    state.status === "error" ||
    (model &&
      (!owner ||
        (invite &&
          !owner.sharedAccounts.some(
            (account) =>
              account.id === invite.id &&
              account.canAddDevice &&
              account.role === invite.role &&
              account.label === invite.label,
          ))));
  if (invalid && invite !== undefined) setInvite(undefined);

  // Retain section headings only. Account rows, credential data and privileged sheets
  // are rebuilt from the live observation, never from the previous transport.
  const [layout, setLayout] = useState<{ own: boolean; shared: boolean } | null>(null);
  const own = Boolean(model?.yourAccount);
  if (model && (layout?.own !== own || layout.shared !== Boolean(owner)))
    setLayout({ own, shared: Boolean(owner) });
  if (state.status === "error" && layout) setLayout(null);

  return { invite, setInvite: openInvite, closeInvite, layout };
}

function useDevicesModel(serverId: string, serverInfo: AccessServerInfo | null, isOnline: boolean) {
  const connection = useHostRuntimeConnection(serverId);
  const runtime = useHostRuntimeSnapshot(serverId);
  const epoch = runtime?.connectionEpoch ?? 0;
  const accountsSupported = serverInfo?.features?.daemonAccounts === true;
  const enabled = Boolean(isOnline && accountsSupported && connection);
  const accountId = serverInfo?.currentAccount?.id;
  const permissions = serverInfo?.permissions;
  const handshake = useMemo(
    () => (accountId && permissions ? { accountId, permissions } : undefined),
    [accountId, permissions],
  );
  const access = useDaemonAccess(connection, enabled, epoch, handshake);
  const clients = useAccessLiveClients(
    connection,
    serverInfo,
    enabled && access.state.status === "ready",
    epoch,
  );
  const [minuteTick, setMinuteTick] = useState(() => Date.now());

  useEffect(() => {
    const timer = window.setInterval(() => setMinuteTick(Date.now()), 60_000);
    return () => window.clearInterval(timer);
  }, []);

  const nowMs =
    access.state.status === "ready"
      ? Math.max(minuteTick, access.state.directoryReceivedAtMs)
      : minuteTick;
  const model = useMemo(
    () =>
      buildDevicesScreenModel({
        daemonAccounts: accountsSupported,
        serverPermissions: serverInfo?.permissions,
        access:
          access.state.status === "ready"
            ? {
                policy: access.state.policy,
                currentAccount: access.state.currentAccount,
                accounts: access.state.accounts,
                invitations: access.state.invitations,
              }
            : null,
        clients,
        deviceKey: access.deviceKey,
        nowMs,
      }),
    [access.deviceKey, access.state, accountsSupported, clients, nowMs, serverInfo?.permissions],
  );
  const actions = useAccessActions(access, {
    passwordConfigured: serverInfo?.passwordConfigured === true,
  });

  return { connection, access, actions, model, nowMs };
}

export function DevicesAccessControlSection({
  serverId,
  serverInfo,
  isOnline,
  children,
}: {
  serverId: string;
  serverInfo: AccessServerInfo | null;
  isOnline: boolean;
  children?: ReactNode;
}) {
  const { t } = useTranslation();
  const { connection, access, actions, model, nowMs } = useDevicesModel(
    serverId,
    serverInfo,
    isOnline,
  );
  const ready = access.state.status === "ready" ? access.state : null;
  const loaded = model && model.mode !== "legacy" ? model : null;
  const { invite, setInvite, closeInvite, layout } = useInvitation(loaded, access.state);
  return (
    <>
      {connection && loaded && ready ? (
        <>
          <DevicesAccessContent
            serverId={serverId}
            serverInfo={serverInfo}
            connection={connection}
            access={access}
            actions={actions}
            model={loaded}
            nowMs={nowMs}
            onInvite={setInvite}
          />
          {children}
        </>
      ) : (
        <>
          <AccessLoadRow state={access.state} reload={access.reload} offline={!isOnline} />
          {layout?.own && (
            <SettingsSection title={t("devices.access.yourAccountTitle")}>
              <SettingsCard>
                <SettingsRow label={t("devices.access.loading")} />
              </SettingsCard>
            </SettingsSection>
          )}
          {layout?.shared && (
            <SettingsSection title={t("devices.access.sharedTitle")}>
              <SettingsCard>
                <SettingsAddRow
                  disabled
                  testID="devices-pair-button"
                  label={t("devices.invite.title")}
                  onPress={closeInvite}
                />
              </SettingsCard>
            </SettingsSection>
          )}
        </>
      )}
      {invite !== undefined && (
        <PairOrInviteModal
          serverId={serverId}
          targetAccount={invite}
          onClose={closeInvite}
          access={ready}
        />
      )}
    </>
  );
}
