import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import { useMutation } from "@tanstack/react-query";
import * as Clipboard from "@/platform/clipboard";
import * as QRCode from "qrcode";
import { Check, Copy } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { Alert, AlertDescription } from "@/ui/alert";
import { Button } from "@/ui/button";
import { Input } from "@/ui/input";
import { Spinner } from "@/ui/spinner";
import { useFetchQuery } from "@/data/query";
import { daemonPairingOfferQueryKey } from "@/data/daemon-pairing";
import { enableOfficialRelayEndpoint } from "@/protocol/relay-endpoints";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { useHostRuntimeConnection, useHostRuntimeSnapshot } from "@/runtime/host-runtime";
import { useSessionStore } from "@/stores/session-store";
import type { DirectEndpoint } from "@/protocol/invite-links";
import {
  MAX_NAME_LENGTH,
  openInviteForm,
  type InviteAudience,
  type InviteConnectionChoice,
  type InviteExpiry,
  type InviteFormModel,
  type InviteFormState,
  type InviteSubmitError,
  type InviteTargetAccount,
} from "./invite-form-model";

const EXPIRY_KEYS: Record<InviteExpiry["unit"], string> = {
  minutes: "devices.invite.expiresMinutes",
  hours: "devices.invite.expiresHours",
  days: "devices.invite.expiresDays",
};
const TAILSCALE_LABEL = "Tailscale";
const TCP_ADDRESS = /^[^\s/]+:\d+$/;

export interface PairOrInviteModalProps {
  serverId: string;
  visible: boolean;
  onClose: () => void;
  targetAccount?: InviteTargetAccount | null;
}

export function PairOrInviteModal({
  serverId,
  visible,
  onClose,
  targetAccount = null,
}: PairOrInviteModalProps) {
  if (!visible) return null;
  return (
    <PairOrInviteSheet
      key={`${serverId}:${targetAccount?.id ?? "self"}`}
      serverId={serverId}
      targetAccount={targetAccount}
      onClose={onClose}
    />
  );
}

function directEndpointsOf(
  status:
    | {
        listen?: string | null;
        extraListeners?: readonly { address: string; state: string }[];
      }
    | undefined,
  tailscaleAddress: string | null,
): DirectEndpoint[] {
  if (!status) return [];
  const addresses = [
    ...(status.listen?.split(",") ?? []),
    ...(status.extraListeners ?? [])
      .filter((listener) => listener.state === "listening")
      .map((listener) => listener.address),
  ]
    .map((address) => address.trim())
    .filter((address) => TCP_ADDRESS.test(address) && address !== tailscaleAddress);
  return [...new Set(addresses)].map((hostPort) => ({ hostPort, useTls: false }));
}

function useInviteEndpoints(serverId: string) {
  const { t } = useTranslation();
  const connection = useHostRuntimeConnection(serverId);
  const runtime = useHostRuntimeSnapshot(serverId);
  const isConnected = runtime?.connectionStatus === "online";
  const epoch = runtime?.connectionEpoch ?? 0;
  const serverInfo = useSessionStore((state) => state.sessions[serverId]?.serverInfo ?? null);
  const passwordConfigured = serverInfo?.passwordConfigured === true;
  const permissions = serverInfo?.permissions;
  const canConfigureRelay = permissions === undefined || permissions.includes("daemon.manage");
  const { config, patchConfig } = useDaemonConfig(serverId);

  const pairingQuery = useFetchQuery({
    queryKey: daemonPairingOfferQueryKey(serverId),
    queryFn: async () => {
      if (!connection) throw new Error(t("workspace.terminal.hostDisconnected"));
      return connection.getDaemonPairingOffer();
    },
    enabled: Boolean(connection && isConnected),
    dataShape: "value",
    staleTimeMs: 0,
    retry: 1,
  });
  const statusQuery = useFetchQuery({
    queryKey: ["invite-endpoints-status", serverId, epoch],
    queryFn: async () => {
      if (!connection) throw new Error(t("workspace.terminal.hostDisconnected"));
      return connection.getDaemonStatus();
    },
    enabled: Boolean(connection && isConnected),
    dataShape: "value",
    staleTimeMs: 0,
    retry: 1,
  });
  const accessQuery = useFetchQuery({
    queryKey: ["invite-access-status", serverId, epoch],
    queryFn: async () => {
      if (!connection) throw new Error(t("workspace.terminal.hostDisconnected"));
      return connection.getAccessStatus();
    },
    enabled: Boolean(connection && isConnected && serverInfo?.features?.daemonAccounts),
    dataShape: "value",
    staleTimeMs: 0,
    retry: 1,
  });
  const enableRelayMutation = useMutation({
    mutationFn: async () => {
      if (!connection) throw new Error(t("workspace.terminal.hostDisconnected"));
      const currentConfig = config ?? (await connection.getDaemonConfig()).config;
      const next = await patchConfig({
        relayEndpoints: enableOfficialRelayEndpoint(currentConfig.relayEndpoints),
      });
      if (!next) throw new Error(t("workspace.terminal.hostDisconnected"));
      await Promise.all([pairingQuery.refetch(), statusQuery.refetch()]);
      return next;
    },
  });

  const endpoints = useMemo(() => {
    if (pairingQuery.isFetching || statusQuery.isFetching || accessQuery.isFetching) return null;
    const offer = pairingQuery.isError ? undefined : pairingQuery.data;
    const offers = offer?.offers ?? [];
    const status = statusQuery.isError ? undefined : statusQuery.data;
    const policy = accessQuery.isError ? undefined : accessQuery.data?.policy;
    const tailscale = status?.tailscale;
    const tailscaleAddress = tailscale?.state === "on" ? (tailscale.address ?? null) : null;
    return {
      admission: policy
        ? {
            protectionOff: policy.mode === "open",
            relayRequiresAuth: policy.relayRequiresAuth,
            passwordConfigured,
          }
        : null,
      relayEndpoints: offers.map((candidate) => ({
        endpointId: candidate.endpointId,
        label: candidate.label,
        pairingUrl: candidate.url,
      })),
      canEnableRelay: canConfigureRelay && offer !== undefined && offers.length === 0,
      directEndpoints: directEndpointsOf(status, tailscaleAddress),
      tailscaleEndpoint: tailscaleAddress ? { hostPort: tailscaleAddress, useTls: false } : null,
    };
  }, [
    accessQuery.data,
    accessQuery.isError,
    accessQuery.isFetching,
    canConfigureRelay,
    pairingQuery.data,
    pairingQuery.isError,
    pairingQuery.isFetching,
    passwordConfigured,
    statusQuery.data,
    statusQuery.isError,
    statusQuery.isFetching,
  ]);

  const currentAccountId =
    isConnected && !accessQuery.isError ? (accessQuery.data?.currentAccount?.id ?? null) : null;
  return {
    endpoints,
    currentAccountId,
    enableRelay: {
      enable: () => {
        enableRelayMutation.mutate();
      },
      isPending: enableRelayMutation.isPending,
      error: enableRelayMutation.error,
    },
  };
}

function PairOrInviteSheet({
  serverId,
  onClose,
  targetAccount,
}: {
  serverId: string;
  onClose: () => void;
  targetAccount: InviteTargetAccount | null;
}) {
  const { t } = useTranslation();
  const connection = useHostRuntimeConnection(serverId);
  const { endpoints, currentAccountId, enableRelay } = useInviteEndpoints(serverId);
  const latestConnection = useRef(connection);
  const latestDisconnectedMessage = useRef(t("workspace.terminal.hostDisconnected"));
  useEffect(() => {
    latestConnection.current = connection;
    latestDisconnectedMessage.current = t("workspace.terminal.hostDisconnected");
  }, [connection, t]);
  const [model] = useState<InviteFormModel>(() =>
    openInviteForm(
      { currentAccountId: null, targetAccount, endpoints: null },
      {
        async createInvitation(request) {
          if (!latestConnection.current) throw new Error(latestDisconnectedMessage.current);
          return latestConnection.current.createAccessInvitation(request);
        },
      },
    ),
  );
  useEffect(() => {
    model.applyCurrentAccount(currentAccountId);
  }, [model, currentAccountId]);
  useEffect(() => {
    model.applyEndpoints(endpoints);
  }, [model, endpoints]);
  const state = useSyncExternalStore(model.subscribe, model.getState, model.getState);
  const sharing = state.step === "share";
  useEffect(() => {
    if (!sharing) return;
    const timer = window.setInterval(() => model.refresh(), 1_000);
    return () => window.clearInterval(timer);
  }, [model, sharing]);

  const handleClose = useCallback(() => onClose(), [onClose]);
  const handleCreate = useCallback(() => {
    void model.submit();
  }, [model]);

  const header = useMemo<SheetHeader>(() => {
    if (sharing) {
      return {
        title: state.recipient
          ? t("devices.invite.shareTitle", { name: state.recipient })
          : t("devices.invite.title"),
      };
    }
    return {
      title: targetAccount
        ? t("devices.invite.addDeviceTitle", { name: targetAccount.label })
        : t("devices.invite.title"),
    };
  }, [sharing, state.recipient, t, targetAccount]);

  let content: ReactNode;
  if (state.step === "share") {
    content = <ShareStep model={model} state={state} onClose={handleClose} />;
  } else {
    content = (
      <FormStep
        model={model}
        state={state}
        enableRelay={enableRelay}
        onSubmit={handleCreate}
        onClose={handleClose}
      />
    );
  }

  return (
    <AdaptiveModalSheet
      visible
      header={header}
      onClose={handleClose}
      dismissable={state.step !== "creating"}
      desktopMaxWidth={480}
      testID="pair-or-invite-sheet"
    >
      {content}
    </AdaptiveModalSheet>
  );
}

function FormStep({
  model,
  state,
  enableRelay,
  onSubmit,
  onClose,
}: {
  model: InviteFormModel;
  state: InviteFormState;
  enableRelay: { enable: () => void; isPending: boolean; error: Error | null };
  onSubmit: () => void;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const busy = state.step === "creating";
  return (
    <div className="flex flex-col gap-4">
      {state.showAudience ? (
        <AudienceOptions value={state.audience} disabled={busy} onChange={model.setAudience} />
      ) : null}
      {state.showNameAndRole ? <NameAndRoleFields model={model} state={state} /> : null}
      <ConnectionField model={model} state={state} />
      {state.openRouteWarning ? (
        <Alert data-testid="pair-or-invite-open-route">
          <AlertDescription>{t("devices.invite.openRouteWarning")}</AlertDescription>
        </Alert>
      ) : null}
      {state.submitError ? (
        <Alert data-testid="pair-or-invite-error">
          <AlertDescription>{submitErrorMessage(state.submitError, t)}</AlertDescription>
        </Alert>
      ) : null}
      {state.relayIsOff ? (
        <Alert data-testid="pair-or-invite-relay-off">
          <AlertDescription>
            {enableRelay.error?.message ?? t("devices.invite.relayOff")}
          </AlertDescription>
          <Button
            size="sm"
            variant="outline"
            disabled={enableRelay.isPending}
            data-testid="pair-or-invite-enable-relay"
            onClick={enableRelay.enable}
          >
            {enableRelay.isPending
              ? t("pairing.device.enablingRelay")
              : t("pairing.device.enableRelay")}
          </Button>
        </Alert>
      ) : null}
      <div className="flex justify-end gap-2">
        <Button
          variant="secondary"
          disabled={busy}
          data-testid="pair-or-invite-cancel"
          onClick={onClose}
        >
          {t("common.actions.cancel")}
        </Button>
        <Button
          disabled={busy || !state.canSubmit}
          data-testid="pair-or-invite-create"
          onClick={onSubmit}
        >
          {busy ? t("devices.invite.creating") : t("devices.invite.create")}
        </Button>
      </div>
    </div>
  );
}

function submitErrorMessage(error: InviteSubmitError, t: TFunction): string {
  if (error.kind === "noLink") return t("devices.invite.noLink");
  return error.message || t("devices.invite.createFailed");
}

function ChoiceButton({
  selected,
  disabled,
  testID,
  onClick,
  children,
}: {
  selected: boolean;
  disabled: boolean;
  testID: string;
  onClick: () => void;
  children: ReactNode;
}) {
  return (
    <Button
      variant={selected ? "default" : "outline"}
      size="sm"
      disabled={disabled}
      data-testid={testID}
      aria-pressed={selected}
      onClick={onClick}
    >
      {children}
    </Button>
  );
}

function AudienceOptions({
  value,
  disabled,
  onChange,
}: {
  value: InviteAudience;
  disabled: boolean;
  onChange: (value: InviteAudience) => void;
}) {
  const { t } = useTranslation();
  const selectSelf = useCallback(() => onChange("self"), [onChange]);
  const selectOther = useCallback(() => onChange("other"), [onChange]);
  return (
    <div className="flex gap-2" data-testid="pair-or-invite-audience">
      <ChoiceButton
        selected={value === "self"}
        disabled={disabled}
        testID="pair-or-invite-audience-self"
        onClick={selectSelf}
      >
        {t("devices.invite.myDevice")}
      </ChoiceButton>
      <ChoiceButton
        selected={value === "other"}
        disabled={disabled}
        testID="pair-or-invite-audience-other"
        onClick={selectOther}
      >
        {t("devices.invite.someoneElse")}
      </ChoiceButton>
    </div>
  );
}

function NameAndRoleFields({ model, state }: { model: InviteFormModel; state: InviteFormState }) {
  const { t } = useTranslation();
  const handleNameChange = useCallback(
    (event: React.ChangeEvent<HTMLInputElement>) => model.setName(event.target.value),
    [model],
  );
  const selectCollaborator = useCallback(() => model.setRole("collaborator"), [model]);
  const selectOwner = useCallback(() => model.setRole("owner"), [model]);
  let nameError: string | null = null;
  if (state.nameError === "required") nameError = t("devices.invite.nameRequired");
  if (state.nameError === "tooLong") {
    nameError = t("devices.invite.nameTooLong", { max: MAX_NAME_LENGTH });
  }
  return (
    <>
      <label
        className="flex flex-col gap-1 text-sm font-medium"
        data-testid="pair-or-invite-name-field"
      >
        {t("devices.invite.name")}
        <Input
          data-testid="pair-or-invite-name"
          value={state.name}
          disabled={state.step === "creating"}
          aria-label={t("devices.invite.name")}
          onChange={handleNameChange}
        />
        {nameError ? <span className="text-xs text-destructive">{nameError}</span> : null}
      </label>
      <div className="flex flex-col gap-1">
        <span className="text-sm font-medium">{t("devices.invite.role")}</span>
        <span className="text-xs text-muted-foreground">{t("devices.invite.roleHint")}</span>
        <div className="flex gap-2" data-testid="pair-or-invite-role">
          <ChoiceButton
            selected={state.role === "collaborator"}
            disabled={state.step === "creating"}
            testID="pair-or-invite-role-collaborator"
            onClick={selectCollaborator}
          >
            {t("devices.access.roleCollaborator")}
          </ChoiceButton>
          <ChoiceButton
            selected={state.role === "owner"}
            disabled={state.step === "creating"}
            testID="pair-or-invite-role-owner"
            onClick={selectOwner}
          >
            {t("devices.access.roleOwner")}
          </ChoiceButton>
        </div>
      </div>
    </>
  );
}

function connectionLabel(choice: InviteConnectionChoice, t: TFunction): string {
  if (choice.kind === "relay") return choice.label?.trim() || t("devices.transport.relay");
  if (choice.kind === "direct") return t("devices.invite.direct");
  return TAILSCALE_LABEL;
}

function connectionChoiceTestID(choice: InviteConnectionChoice): string {
  if (choice.kind === "relay" && choice.id.startsWith("relay:")) {
    return `relay-${choice.id.slice("relay:".length)}`;
  }
  return choice.kind;
}

function ConnectionChoice({
  choice,
  selected,
  disabled,
  onSelect,
}: {
  choice: InviteConnectionChoice;
  selected: boolean;
  disabled: boolean;
  onSelect: (connectionId: string) => void;
}) {
  const { t } = useTranslation();
  const handleSelect = useCallback(() => onSelect(choice.id), [choice.id, onSelect]);
  return (
    <ChoiceButton
      selected={selected}
      disabled={disabled}
      testID={`pair-or-invite-connection-${connectionChoiceTestID(choice)}`}
      onClick={handleSelect}
    >
      {connectionLabel(choice, t)}
    </ChoiceButton>
  );
}

function ConnectionField({ model, state }: { model: InviteFormModel; state: InviteFormState }) {
  const { t } = useTranslation();
  if (state.loading) {
    return (
      <div className="flex justify-center py-4">
        <Spinner className="text-muted-foreground" />
      </div>
    );
  }
  if (state.connections.length === 0) {
    return (
      <Alert data-testid="pair-or-invite-no-address">
        <AlertDescription>{t("devices.invite.noAddress")}</AlertDescription>
      </Alert>
    );
  }
  if (state.connections.length === 1 && state.connectionLost === null) return null;
  return (
    <div className="flex flex-col gap-2">
      <span className="text-sm font-medium">{t("devices.invite.connection")}</span>
      {state.connectionLost ? (
        <Alert data-testid="pair-or-invite-connection-lost">
          <AlertDescription>
            {t("devices.invite.connectionLost", {
              connection: connectionLabel(state.connectionLost, t),
            })}
          </AlertDescription>
        </Alert>
      ) : null}
      <div className="flex flex-wrap gap-2" data-testid="pair-or-invite-connection">
        {state.connections.map((choice) => (
          <ConnectionChoice
            key={choice.id}
            choice={choice}
            selected={state.connection === choice.id}
            disabled={state.step === "creating"}
            onSelect={model.setConnection}
          />
        ))}
      </div>
    </div>
  );
}

function ShareStep({
  model,
  state,
  onClose,
}: {
  model: InviteFormModel;
  state: Extract<InviteFormState, { step: "share" }>;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const [copied, setCopied] = useState(false);
  const { link, linkKind, expiry, expired, recipient } = state;
  const qrQuery = useFetchQuery({
    queryKey: ["pair-or-invite-qr", link],
    queryFn: () =>
      QRCode.toString(link, { type: "svg", errorCorrectionLevel: "M", margin: 1, width: 480 }),
    enabled: Boolean(link) && !expired,
    dataShape: "value",
    staleTimeMs: 5 * 60 * 1000,
  });
  const markup = useMemo(() => (qrQuery.data ? { __html: qrQuery.data } : null), [qrQuery.data]);
  const handleCopy = useCallback(() => {
    void Clipboard.writeText(link).then(() => {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 2_000);
      return undefined;
    });
  }, [link]);
  const handleStartOver = useCallback(() => model.startOver(), [model]);
  if (expired) {
    return (
      <div className="flex flex-col gap-3" data-testid="pair-or-invite-expired">
        <Alert>
          <AlertDescription>{t("devices.invite.expired")}</AlertDescription>
        </Alert>
        <Button
          size="sm"
          variant="outline"
          data-testid="pair-or-invite-create-new"
          onClick={handleStartOver}
        >
          {t("devices.invite.createNew")}
        </Button>
        <div className="flex justify-end">
          <Button variant="secondary" data-testid="pair-or-invite-done" onClick={onClose}>
            {t("devices.invite.done")}
          </Button>
        </div>
      </div>
    );
  }
  let hint: string;
  if (linkKind === "open") {
    hint = recipient
      ? t("devices.invite.shareHintNamed", { name: recipient })
      : t("devices.invite.shareHint");
  } else {
    hint = recipient
      ? t("devices.invite.shareHintAddressNamed", { name: recipient })
      : t("devices.invite.shareHintAddress");
  }
  return (
    <div className="flex flex-col gap-3">
      <span className="text-center text-sm text-muted-foreground">{hint}</span>
      <div className="flex aspect-square w-[304px] max-w-full items-center justify-center self-center rounded-xl border bg-white p-3">
        {markup ? (
          <div
            role="img"
            aria-label={t("pairing.device.qrAccessibility")}
            className="size-full [&>svg]:size-full"
            dangerouslySetInnerHTML={markup}
          />
        ) : (
          <Spinner className="text-muted-foreground" />
        )}
      </div>
      <div className="flex items-center gap-2">
        <Input
          readOnly
          value={link}
          aria-label={t("pairing.link.label")}
          data-testid="pair-or-invite-link"
        />
        <Button variant="outline" size="sm" data-testid="pair-or-invite-copy" onClick={handleCopy}>
          {copied ? <Check data-icon="inline-start" /> : <Copy data-icon="inline-start" />}
          {copied ? t("pairing.device.copied") : t("pairing.device.copy")}
        </Button>
      </div>
      <span
        className="text-center text-sm text-muted-foreground"
        data-testid="pair-or-invite-expiry"
      >
        {t(EXPIRY_KEYS[expiry.unit], { count: expiry.count })}
      </span>
      <div className="flex justify-end">
        <Button variant="secondary" data-testid="pair-or-invite-done" onClick={onClose}>
          {t("devices.invite.done")}
        </Button>
      </div>
    </div>
  );
}

export function DevicesPairAction({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const serverInfo = useSessionStore((state) => state.sessions[serverId]?.serverInfo ?? null);
  const online = useHostRuntimeSnapshot(serverId)?.connectionStatus === "online";
  const [visible, setVisible] = useState(false);
  const openModal = useCallback(() => setVisible(true), []);
  const closeModal = useCallback(() => setVisible(false), []);
  if (!online || serverInfo?.features?.daemonAccounts !== true) return null;
  const permissions = serverInfo.permissions;
  if (permissions !== undefined && !permissions.includes("access.manage")) return null;
  return (
    <div className="mb-4 flex justify-end">
      <Button variant="secondary" data-testid="devices-pair-button" onClick={openModal}>
        {t("devices.invite.title")}
      </Button>
      <PairOrInviteModal serverId={serverId} visible={visible} onClose={closeModal} />
    </div>
  );
}
