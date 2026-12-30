import {
  useCallback,
  useMemo,
  useState,
  type ChangeEvent,
  type KeyboardEvent,
  type RefObject,
} from "react";
import { useTranslation } from "react-i18next";
import { Eye, EyeOff, FormInput, Link, Link2, X } from "lucide-react";
import { useThemeObject } from "@/app/theme-object";
import { useIsCompactFormFactor } from "@/constants/layout";
import {
  canSwitchToForm,
  editForm,
  editHost,
  editPromptPassword,
  editUri,
  openDirectConnection,
  promptForPassword,
  resolveDirectConnectionResult,
  switchMode,
  type DirectConnectionInput,
  type DirectConnectionMode,
  type DirectConnectionResolvedValue,
} from "@/hosts/direct-connection";
import { useHostMutations, useHosts } from "@/runtime/host-runtime";
import type { HostConnection, HostProfile } from "@/types/host-connection";
import { Button } from "@/ui/button";
import { Checkbox } from "@/ui/checkbox";
import { Field, FieldLabel } from "@/ui/field";
import { Input } from "@/ui/input";
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from "@/ui/input-group";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/ui/tabs";
import { pairWithOfferUrl, parsePairingOfferUrl } from "@/utils/pair-offer";
import { useOfferConfirmation } from "@/hosts/use-offer-confirmation";
import {
  getConnectionAuthFailureReason,
  getConnectionHelloRejection,
} from "@/utils/test-daemon-connection";
import {
  canRecoverWithPassword,
  resolveHostRefusal,
  type HostRefusalPresentation,
} from "@/hosts/host-refusal";
import { HostRefusalInlineAlert } from "@/hosts/host-refusal-body";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import {
  buildConnectionFailureCopy,
  type ConnectionFailureLabels,
} from "@/hosts/connection-failure-copy";
import { classifyConnectionFailure, type ConnectionFailure } from "@/hosts/connection-failure";
import type { ConnectionOffer } from "@/protocol/connection-offer";
import { ConnectionFailureDetails } from "@/hosts/connection-failure-details";

const LABEL = "text-sm leading-[normal] font-medium text-muted-foreground";

function resolveRefusalHostName(
  resolved: DirectConnectionResolvedValue,
  daemons: readonly HostProfile[],
  t: (key: string) => string,
): string {
  if (resolved.kind === "offer") {
    const parsed = parsePairingOfferUrl(resolved.offerUrl);
    if (!parsed.ok) return t("pairing.unknownHost");
    const saved = daemons.find((daemon) => daemon.serverId === parsed.offer.serverId);
    return saved?.label.trim() || parsed.offer.serverId;
  }
  if (resolved.kind === "relay") {
    const saved = daemons.find((daemon) => daemon.serverId === resolved.serverId);
    return saved?.label.trim() || resolved.serverId;
  }
  if (resolved.kind === "socket" || resolved.kind === "pipe") return resolved.path;
  return resolved.endpoint;
}
function relayOfferFromResolved(
  resolved: Extract<DirectConnectionResolvedValue, { kind: "relay" }>,
  invite?: string,
): ConnectionOffer {
  const common = {
    serverId: resolved.serverId,
    daemonPublicKeyB64: resolved.daemonPublicKeyB64,
    ...(resolved.minimumSecurityMode ? { minimumSecurityMode: resolved.minimumSecurityMode } : {}),
    ...(resolved.label ? { label: resolved.label } : {}),
    ...(invite ? { invite } : {}),
  };
  if (resolved.routeId) {
    return {
      v: 3,
      ...common,
      relay: {
        endpoint: resolved.relayEndpoint,
        useTls: resolved.useTls,
        routeId: resolved.routeId,
      },
    };
  }
  return {
    v: 2,
    ...common,
    relay: { endpoint: resolved.relayEndpoint, useTls: resolved.useTls },
  };
}

function resolutionErrorMessage(
  error: "host_required" | "invalid_port" | "invalid_connection",
  labels: ConnectionFailureLabels & {
    hostRequired: string;
    invalidPort: string;
    invalidConnection: string;
  },
): string {
  switch (error) {
    case "host_required":
      return labels.hostRequired;
    case "invalid_port":
      return labels.invalidPort;
    case "invalid_connection":
      return labels.invalidConnection;
  }
}

function endpointLabelForResolved(resolved: DirectConnectionResolvedValue): string {
  switch (resolved.kind) {
    case "tcp":
      return resolved.endpoint;
    case "socket":
    case "pipe":
      return resolved.path;
    case "relay":
      return resolved.relayEndpoint;
    case "offer":
      return resolved.offerUrl;
  }
}

function connectionTypeForResolved(resolved: DirectConnectionResolvedValue): string {
  if (resolved.kind === "tcp") return "directTcp";
  if (resolved.kind === "offer") return "relay";
  return resolved.kind;
}

function combineFailureCopy(input: {
  title: string;
  detail: string | null;
  rawDetail: string | null;
  t: (key: string, options?: Record<string, string>) => string;
}): string {
  const { title, detail, rawDetail, t } = input;
  if (rawDetail && detail && rawDetail !== detail) {
    return `${title}\n${detail}\n${t("pairing.direct.errors.details", { detail: rawDetail })}`;
  }
  return detail ? `${title}\n${detail}` : title;
}

export interface AddHostModalProps {
  visible: boolean;
  onClose: () => void;
  onCancel?: () => void;
  returnFocusRef?: RefObject<HTMLElement | null>;
  onSaved?: (result: {
    profile: HostProfile;
    serverId: string;
    hostname: string | null;
    isNewHost: boolean;
  }) => void;
}

function PasswordVisibilityButton({
  visible,
  onToggle,
  hideLabel,
  showLabel,
}: {
  visible: boolean;
  onToggle: () => void;
  hideLabel: string;
  showLabel: string;
}) {
  return (
    <InputGroupAddon align="inline-end">
      <InputGroupButton
        size="icon-xs"
        onClick={onToggle}
        aria-label={visible ? hideLabel : showLabel}
        data-testid="direct-password-visibility-toggle"
      >
        {visible ? <EyeOff /> : <Eye />}
      </InputGroupButton>
    </InputGroupAddon>
  );
}

export function AddHostModal({
  visible,
  onClose,
  onCancel,
  onSaved,
  returnFocusRef,
}: AddHostModalProps) {
  const theme = useThemeObject();
  const isCompact = useIsCompactFormFactor();
  const { t } = useTranslation();
  const daemons = useHosts();
  const hostMutations = useHostMutations();
  const { probeAndUpsertConnection, probeAndUpsertDirectConnection, upsertRelayConnection } =
    hostMutations;

  const [input, setInput] = useState<DirectConnectionInput>(() => openDirectConnection());
  const [isPasswordVisible, setIsPasswordVisible] = useState(false);
  const [isSaving, setIsSaving] = useState(false);
  const [errorMessage, setErrorMessage] = useState("");
  const [connectionFailure, setConnectionFailure] = useState<{
    failure: ConnectionFailure;
    raw: string | null;
  } | null>(null);
  const [refusalPresentation, setRefusalPresentation] = useState<HostRefusalPresentation | null>(
    null,
  );
  const { confirmOffer, resetOfferConfirmation } = useOfferConfirmation();

  const clearFailures = useCallback(() => {
    setErrorMessage("");
    setRefusalPresentation(null);
    setConnectionFailure(null);
  }, []);

  const clearInput = useCallback(() => {
    setInput(openDirectConnection());
    setIsPasswordVisible(false);
    clearFailures();
  }, [clearFailures]);

  const connectIcon = useMemo(
    () => <Link2 size={16} color={theme.colors.accentForeground} />,
    [theme.colors.accentForeground],
  );
  const directConnectionLabels = useMemo<
    ConnectionFailureLabels & {
      hostRequired: string;
      invalidPort: string;
      invalidConnection: string;
    }
  >(
    () => ({
      hostRequired: t("pairing.direct.errors.hostRequired"),
      invalidPort: t("pairing.direct.errors.invalidPort"),
      invalidConnection: t("pairing.direct.errors.invalidConnection"),
      failedToConnect: (endpoint) => t("pairing.direct.errors.failedToConnect", { endpoint }),
      noAdditionalDetails: (detail) => t("pairing.direct.errors.noAdditionalDetails", { detail }),
      timedOut: t("pairing.direct.errors.timedOut"),
      refused: t("pairing.direct.errors.refused"),
      hostNotFound: t("pairing.direct.errors.hostNotFound"),
      hostUnreachable: t("pairing.direct.errors.hostUnreachable"),
      tlsError: t("pairing.direct.errors.tlsError"),
      relayUnavailable: t("pairing.direct.errors.relayUnavailable"),
      e2eeFailed: t("pairing.direct.errors.e2eeFailed"),
      connectionClosed: t("pairing.direct.errors.connectionClosed"),
      helloRefused: t("pairing.direct.errors.helloRefused"),
      unableToConnect: t("pairing.direct.errors.unableToConnect"),
    }),
    [t],
  );

  const handleClose = useCallback(() => {
    if (isSaving) return;
    clearInput();
    resetOfferConfirmation();
    onClose();
  }, [clearInput, isSaving, onClose, resetOfferConfirmation]);

  const handleCancel = useCallback(() => {
    if (isSaving) return;
    clearInput();
    (onCancel ?? onClose)();
  }, [clearInput, isSaving, onCancel, onClose]);

  const header = useMemo<SheetHeader>(
    () => ({
      title: t("pairing.direct.title"),
      back: isCompact && onCancel && !isSaving ? { onPress: handleCancel } : undefined,
      actions: isCompact ? (
        <Button
          aria-label={t("common.actions.close")}
          className="size-11"
          variant="ghost"
          size="icon-sm"
          onClick={handleClose}
          disabled={isSaving}
        >
          <X />
        </Button>
      ) : undefined,
    }),
    [handleCancel, handleClose, isCompact, isSaving, onCancel, t],
  );

  const formSwitchAllowed = canSwitchToForm(input);

  const handleModeChange = useCallback(
    (nextMode: string) => {
      if (nextMode !== "form" && nextMode !== "uri") return;
      if (nextMode === "form" && !formSwitchAllowed) return;
      clearFailures();
      setInput((prev) => switchMode(prev, nextMode as DirectConnectionMode));
    },
    [clearFailures, formSwitchAllowed],
  );

  const handleHostChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      clearFailures();
      setInput((prev) => editHost(prev, event.target.value));
    },
    [clearFailures],
  );

  const handlePortChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      clearFailures();
      setInput((prev) => editForm(prev, { port: event.target.value }));
    },
    [clearFailures],
  );

  const handlePasswordChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      clearFailures();
      setInput((prev) =>
        prev.type === "uri"
          ? editPromptPassword(prev, event.target.value)
          : editForm(prev, { password: event.target.value }),
      );
    },
    [clearFailures],
  );

  const handleUriChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      clearFailures();
      setInput((prev) => editUri(prev, event.target.value));
    },
    [clearFailures],
  );

  const handleToggleUseTls = useCallback(() => {
    clearFailures();
    setInput((prev) => (prev.type === "form" ? editForm(prev, { useTls: !prev.useTls }) : prev));
  }, [clearFailures]);

  const togglePasswordVisibility = useCallback(() => {
    setIsPasswordVisible((prev) => !prev);
  }, []);

  const saveLocalConnection = useCallback(
    async (resolved: Extract<DirectConnectionResolvedValue, { kind: "socket" | "pipe" }>) => {
      const connection: HostConnection =
        resolved.kind === "socket"
          ? { id: `socket:${resolved.path}`, type: "directSocket", path: resolved.path }
          : { id: `pipe:${resolved.path}`, type: "directPipe", path: resolved.path };
      const { profile, serverId, hostname } = await probeAndUpsertConnection({ connection });
      onSaved?.({
        profile,
        serverId,
        hostname,
        isNewHost: !daemons.some((d) => d.serverId === serverId),
      });
      handleClose();
    },
    [daemons, handleClose, onSaved, probeAndUpsertConnection],
  );

  const saveRelayResolution = useCallback(
    async (resolved: Extract<DirectConnectionResolvedValue, { kind: "relay" }>): Promise<void> => {
      const isNewHost = !daemons.some((daemon) => daemon.serverId === resolved.serverId);
      const relayOffer = relayOfferFromResolved(resolved, resolved.invite);
      if (!(await confirmOffer(relayOffer))) return;
      if (resolved.invite) {
        const offer = relayOffer;
        const { profile, hostname } = await pairWithOfferUrl({
          rawUrl: "",
          offer,
          knownServerIds: daemons.map((daemon) => daemon.serverId),
          existingHosts: daemons,
          upsert: (_url, _hostname, password) =>
            hostMutations.upsertConnectionFromOffer(offer, undefined, password),
          ...(resolved.password ? { daemonPassword: resolved.password } : {}),
        });
        onSaved?.({ profile, serverId: resolved.serverId, hostname, isNewHost });
        handleClose();
        return;
      }
      const profile = await upsertRelayConnection({
        serverId: resolved.serverId,
        relayEndpoint: resolved.relayEndpoint,
        useTls: resolved.useTls,
        daemonPublicKeyB64: resolved.daemonPublicKeyB64,
        ...(resolved.routeId ? { routeId: resolved.routeId } : {}),
        ...(resolved.minimumSecurityMode
          ? { minimumSecurityMode: resolved.minimumSecurityMode }
          : {}),
        ...(resolved.label ? { relayRouteLabel: resolved.label } : {}),
        ...(resolved.password ? { password: resolved.password } : {}),
      });
      onSaved?.({ profile, serverId: resolved.serverId, hostname: profile.label, isNewHost });
      handleClose();
    },
    [confirmOffer, daemons, handleClose, hostMutations, onSaved, upsertRelayConnection],
  );

  const executeResolvedSave = useCallback(
    async (
      resolved: Extract<ReturnType<typeof resolveDirectConnectionResult>, { ok: true }>["value"],
    ) => {
      if (resolved.kind === "offer") {
        const parsedOffer = parsePairingOfferUrl(resolved.offerUrl);
        if (!parsedOffer.ok) {
          setErrorMessage(directConnectionLabels.invalidConnection);
          setConnectionFailure(null);
          return;
        }
        if (!(await confirmOffer(parsedOffer.offer))) return;
        const { profile, hostname, isNewHost } = await pairWithOfferUrl({
          rawUrl: resolved.offerUrl,
          offer: parsedOffer.offer,
          knownServerIds: daemons.map((daemon) => daemon.serverId),
          existingHosts: daemons,
          upsert: hostMutations.upsertConnectionFromOfferUrl,
          ...(resolved.password ? { daemonPassword: resolved.password } : {}),
        });
        onSaved?.({ profile, serverId: parsedOffer.offer.serverId, hostname, isNewHost });
        handleClose();
        return;
      }

      if (resolved.kind === "relay") {
        await saveRelayResolution(resolved);
        return;
      }

      if (resolved.kind === "socket" || resolved.kind === "pipe") {
        await saveLocalConnection(resolved);
        return;
      }
      const { profile, serverId, hostname } = await probeAndUpsertDirectConnection({
        endpoint: resolved.endpoint,
        useTls: resolved.useTls,
        ...(resolved.password ? { password: resolved.password } : {}),
        ...(resolved.invite ? { invite: resolved.invite } : {}),
      });
      const isNewHost = !daemons.some((daemon) => daemon.serverId === serverId);
      onSaved?.({ profile, serverId, hostname, isNewHost });
      handleClose();
    },
    [
      confirmOffer,
      daemons,
      directConnectionLabels.invalidConnection,
      handleClose,
      hostMutations,
      onSaved,
      probeAndUpsertDirectConnection,
      saveLocalConnection,
      saveRelayResolution,
    ],
  );

  const handleSave = useCallback(async () => {
    if (isSaving) return;

    const resolution = resolveDirectConnectionResult(input);
    if (!resolution.ok) {
      clearFailures();
      setErrorMessage(resolutionErrorMessage(resolution.error, directConnectionLabels));
      return;
    }

    const resolved = resolution.value;
    setIsSaving(true);
    clearFailures();

    try {
      await executeResolvedSave(resolved);
    } catch (error) {
      const rejection = getConnectionHelloRejection(error);
      if (rejection) {
        const hostName = resolveRefusalHostName(resolved, daemons, t);
        setRefusalPresentation(
          resolveHostRefusal({
            rejection,
            hostName,
            t,
            canUpdateApp: true,
            canScanQr: false,
          }),
        );
        if (input.type === "uri" && canRecoverWithPassword(rejection)) {
          const authFailure = getConnectionAuthFailureReason(error) ?? "password_required";
          setInput((prev) => promptForPassword(prev, authFailure));
        }
        return;
      }
      const connectionType = connectionTypeForResolved(resolved);
      const {
        title,
        detail,
        raw: rawDetail,
      } = buildConnectionFailureCopy({
        endpoint: endpointLabelForResolved(resolved),
        error,
        labels: directConnectionLabels,
        connectionType,
      });
      setConnectionFailure({
        failure: classifyConnectionFailure(error, { connectionType }),
        raw: rawDetail,
      });
      setErrorMessage(combineFailureCopy({ title, detail, rawDetail, t }));
    } finally {
      setIsSaving(false);
    }
  }, [clearFailures, daemons, directConnectionLabels, executeResolvedSave, input, isSaving, t]);

  const handleConnectClick = useCallback(() => {
    void handleSave();
  }, [handleSave]);

  const handleEnterKey = useCallback(
    (event: KeyboardEvent<HTMLInputElement>) => {
      if (event.key === "Enter" && !event.nativeEvent.isComposing) {
        void handleSave();
      }
    },
    [handleSave],
  );

  const footer = useMemo(
    () => (
      <div className="flex w-full flex-row gap-3">
        <Button
          className="h-11 flex-1 md:h-8"
          variant="secondary"
          onClick={handleCancel}
          disabled={isSaving}
          data-testid="direct-cancel"
        >
          {t("pairing.direct.actions.cancel")}
        </Button>
        <Button
          className="h-11 flex-1 md:h-8"
          variant="default"
          onClick={handleConnectClick}
          data-testid="direct-host-submit"
          disabled={isSaving}
        >
          {connectIcon}
          {isSaving ? t("pairing.direct.actions.connecting") : t("pairing.direct.actions.connect")}
        </Button>
      </div>
    ),
    [connectIcon, handleCancel, handleConnectClick, isSaving, t],
  );

  return (
    <AdaptiveModalSheet
      visible={visible}
      onClose={handleClose}
      header={header}
      headerClassName="shrink-0 justify-center border-b px-6 py-5 md:-mx-4 md:-mt-4 md:min-h-16 md:py-4 md:pr-12"
      contentClassName="px-2 pt-6 pb-2 md:pt-2"
      footer={footer}
      footerClassName="shrink-0 border-t px-6 md:py-3"
      tallOnCompact
      autoFocusOnCompact
      returnFocusRef={returnFocusRef}
      testID="add-host-modal"
    >
      <div className="flex flex-col gap-4">
        <Tabs
          value={input.type}
          onValueChange={handleModeChange}
          className="gap-4"
          data-testid="direct-mode"
        >
          <TabsList
            aria-label={t("pairing.direct.title")}
            className="grid w-full grid-cols-2 rounded-full group-data-horizontal/tabs:h-11 md:group-data-horizontal/tabs:h-8"
          >
            <TabsTrigger
              value="form"
              disabled={!formSwitchAllowed || isSaving}
              title={!formSwitchAllowed ? t("pairing.direct.modes.uriOnlyLink") : undefined}
              className="h-full rounded-full"
              data-testid="direct-mode-form"
            >
              <FormInput aria-hidden="true" />
              {t("pairing.direct.modes.form")}
            </TabsTrigger>
            <TabsTrigger
              value="uri"
              disabled={isSaving}
              className="h-full rounded-full"
              data-testid="direct-mode-uri"
            >
              <Link aria-hidden="true" />
              {t("pairing.direct.modes.uri")}
            </TabsTrigger>
          </TabsList>

          {input.type === "form" ? (
            <TabsContent value="form" className="flex flex-col gap-4 md:min-h-[10.75rem]">
              <div className="grid grid-cols-[minmax(0,1fr)_112px] gap-3">
                <div className="flex flex-col gap-2">
                  <label className={LABEL} htmlFor="direct-host-input">
                    {t("pairing.direct.fields.host")}
                  </label>
                  <Input
                    className="h-11 md:h-8"
                    id="direct-host-input"
                    data-testid="direct-host-input"
                    aria-label={t("pairing.direct.fields.host")}
                    value={input.host}
                    onChange={handleHostChange}
                    onKeyDown={handleEnterKey}
                    placeholder="localhost"
                    autoCapitalize="none"
                    autoCorrect="off"
                    readOnly={isSaving}
                  />
                </div>
                <div className="flex flex-col gap-2">
                  <label className={LABEL} htmlFor="direct-port-input">
                    {t("pairing.direct.fields.port")}
                  </label>
                  <Input
                    className="h-11 md:h-8"
                    id="direct-port-input"
                    data-testid="direct-port-input"
                    aria-label={t("pairing.direct.fields.port")}
                    value={input.port}
                    onChange={handlePortChange}
                    onKeyDown={handleEnterKey}
                    placeholder="6777"
                    inputMode="numeric"
                    readOnly={isSaving}
                  />
                </div>
              </div>

              <Field orientation="horizontal" className="items-center gap-2">
                <Checkbox
                  id="direct-ssl-toggle"
                  data-testid="direct-ssl-toggle"
                  checked={input.useTls}
                  onCheckedChange={handleToggleUseTls}
                  disabled={isSaving}
                />
                <FieldLabel
                  htmlFor="direct-ssl-toggle"
                  className="cursor-pointer text-sm font-normal"
                >
                  {t("pairing.direct.fields.useSsl")}
                </FieldLabel>
              </Field>

              <div className="flex flex-col gap-2">
                <div className="flex items-center justify-between">
                  <label className={LABEL} htmlFor="direct-password-input">
                    {t("pairing.direct.fields.password")}
                  </label>
                  <span className="text-xs text-muted-foreground">
                    {t("pairing.direct.fields.optional")}
                  </span>
                </div>
                <InputGroup className="h-11 md:h-8">
                  <InputGroupInput
                    id="direct-password-input"
                    data-testid="direct-password-input"
                    aria-label={t("pairing.direct.fields.password")}
                    placeholder={t("pairing.direct.fields.optional")}
                    type={isPasswordVisible ? "text" : "password"}
                    value={input.password}
                    onChange={handlePasswordChange}
                    onKeyDown={handleEnterKey}
                    autoCapitalize="none"
                    autoCorrect="off"
                    readOnly={isSaving}
                  />
                  <PasswordVisibilityButton
                    visible={isPasswordVisible}
                    onToggle={togglePasswordVisibility}
                    hideLabel={t("pairing.direct.passwordVisibility.hide")}
                    showLabel={t("pairing.direct.passwordVisibility.show")}
                  />
                </InputGroup>
              </div>
            </TabsContent>
          ) : (
            <TabsContent value="uri" className="flex flex-col gap-4 md:min-h-[10.75rem]">
              <div className="flex flex-col gap-2">
                <label className={LABEL} htmlFor="direct-host-uri-input">
                  {t("pairing.direct.fields.connectionUri")}
                </label>
                <Input
                  className="h-11 md:h-8"
                  id="direct-host-uri-input"
                  data-testid="direct-host-uri-input"
                  aria-label={t("pairing.direct.fields.connectionUri")}
                  value={input.uri}
                  onChange={handleUriChange}
                  onKeyDown={handleEnterKey}
                  placeholder="tcp://localhost:6777?ssl=true"
                  autoCapitalize="none"
                  autoCorrect="off"
                  inputMode="url"
                  readOnly={isSaving}
                />
                {!formSwitchAllowed ? (
                  <span className="text-xs text-muted-foreground">
                    {t("pairing.direct.modes.uriOnlyLink")}
                  </span>
                ) : null}
              </div>

              {input.passwordPrompt ? (
                <div className="flex flex-col gap-2">
                  <label className={LABEL} htmlFor="direct-uri-password-input">
                    {t("pairing.direct.fields.password")}
                  </label>
                  <InputGroup className="h-11 md:h-8">
                    <InputGroupInput
                      id="direct-uri-password-input"
                      data-testid="direct-uri-password-input"
                      aria-label={t("pairing.hostPassword.label")}
                      placeholder={t("pairing.hostPassword.label")}
                      type={isPasswordVisible ? "text" : "password"}
                      value={input.passwordPrompt.password}
                      onChange={handlePasswordChange}
                      onKeyDown={handleEnterKey}
                      autoCapitalize="none"
                      autoCorrect="off"
                      readOnly={isSaving}
                    />
                    <PasswordVisibilityButton
                      visible={isPasswordVisible}
                      onToggle={togglePasswordVisibility}
                      hideLabel={t("pairing.direct.passwordVisibility.hide")}
                      showLabel={t("pairing.direct.passwordVisibility.show")}
                    />
                  </InputGroup>
                </div>
              ) : null}
            </TabsContent>
          )}
        </Tabs>

        {errorMessage ? (
          <span
            className="whitespace-pre-line text-sm leading-[normal] text-destructive"
            data-testid="direct-error"
          >
            {errorMessage}
          </span>
        ) : null}
        {connectionFailure ? (
          <ConnectionFailureDetails
            failure={connectionFailure.failure}
            raw={connectionFailure.raw}
            hideSummary
            hideDescription
            testID="direct-connection-failure"
            onRetry={handleConnectClick}
          />
        ) : null}
        {refusalPresentation ? (
          <HostRefusalInlineAlert presentation={refusalPresentation} testID="direct-host-refusal" />
        ) : null}
      </div>
    </AdaptiveModalSheet>
  );
}
