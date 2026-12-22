import { useCallback, useMemo, useState, type ChangeEvent, type KeyboardEvent } from "react";
import { useTranslation } from "react-i18next";
import { Eye, EyeOff, Link2 } from "lucide-react";
import { useThemeObject } from "@/app/theme-object";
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
import { createRemoteSshHostConnection } from "@/types/host-connection";
import { Button } from "@/ui/button";
import { Checkbox } from "@/ui/checkbox";
import { Field, FieldLabel } from "@/ui/field";
import { Input } from "@/ui/input";
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from "@/ui/input-group";
import { Tabs, TabsList, TabsTrigger } from "@/ui/tabs";
import { pairWithOfferUrl, parsePairingOfferUrl } from "@/utils/pair-offer";
import { useOfferConfirmation } from "@/hosts/use-offer-confirmation";
import {
  DaemonConnectionTestError,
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

interface DirectConnectionLabels {
  hostRequired: string;
  invalidPort: string;
  invalidConnection: string;
  failedToConnect: (endpoint: string) => string;
  noAdditionalDetails: (detail: string) => string;
  timedOut: string;
  refused: string;
  hostNotFound: string;
  hostUnreachable: string;
  tlsError: string;
  relayUnavailable?: string;
  unableToConnect: string;
}

const LABEL = "text-sm leading-[normal] font-medium text-muted-foreground";

function normalizeTransportMessage(message: string | null | undefined): string | null {
  if (!message) return null;
  const trimmed = message.trim();
  return trimmed.length > 0 ? trimmed : null;
}

function formatTechnicalTransportDetails(
  details: (string | null)[],
  labels: DirectConnectionLabels,
): string | null {
  const unique = Array.from(
    new Set(
      details
        .map((value) => normalizeTransportMessage(value))
        .filter((value): value is string => Boolean(value)),
    ),
  );

  if (unique.length === 0) return null;

  const allGeneric = unique.every((value) => {
    const lower = value.toLowerCase();
    return lower === "transport error" || lower === "transport closed";
  });

  if (allGeneric) {
    return labels.noAdditionalDetails(unique[0] ?? "");
  }

  return unique.join(" — ");
}

function tRelayUnavailable(labels: DirectConnectionLabels): string {
  return labels.relayUnavailable ?? labels.unableToConnect;
}

// eslint-disable-next-line complexity
export function buildConnectionFailureCopy(input: {
  endpoint: string;
  error: unknown;
  labels: DirectConnectionLabels;
}): { title: string; detail: string | null; raw: string | null } {
  const { endpoint, error, labels } = input;
  const title = labels.failedToConnect(endpoint);

  const raw = (() => {
    if (error instanceof DaemonConnectionTestError) {
      return (
        formatTechnicalTransportDetails([error.reason, error.lastError], labels) ??
        normalizeTransportMessage(error.message)
      );
    }
    if (error instanceof Error) {
      return normalizeTransportMessage(error.message);
    }
    return null;
  })();

  const rawLower = raw?.toLowerCase() ?? "";
  const helloRejection = error instanceof DaemonConnectionTestError ? error.helloRejection : null;
  let detail: string | null = null;

  if (raw === "Incorrect password" || raw === "Password required") {
    detail = raw;
  } else if (
    helloRejection &&
    helloRejection.reason !== "incorrect_password" &&
    helloRejection.reason !== "password_required"
  ) {
    detail = helloRejection.message ?? raw ?? labels.unableToConnect;
  } else if (rawLower.includes("timed out") || rawLower.includes("timeout")) {
    detail = labels.timedOut;
  } else if (
    rawLower.includes("econnrefused") ||
    rawLower.includes("connection refused") ||
    rawLower.includes("err_connection_refused")
  ) {
    detail = labels.refused;
  } else if (rawLower.includes("enotfound") || rawLower.includes("unable to resolve host")) {
    detail = labels.hostNotFound;
  } else if (
    rawLower.includes("certificate") ||
    rawLower.includes("certpathvalidator") ||
    rawLower.includes("trust anchor") ||
    rawLower.includes("tls") ||
    rawLower.includes("ssl")
  ) {
    detail = labels.tlsError;
  } else if (rawLower.includes("not found")) {
    detail = labels.hostNotFound;
  } else if (rawLower.includes("ehostunreach") || rawLower.includes("host is unreachable")) {
    detail = labels.hostUnreachable;
  } else if (
    rawLower.includes("relay") &&
    (rawLower.includes("unavailable") ||
      rawLower.includes("failed") ||
      rawLower.includes("disconnected"))
  ) {
    detail = tRelayUnavailable(labels);
  } else {
    detail = labels.unableToConnect;
  }

  return { title, detail, raw };
}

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
  if (resolved.kind === "ssh") return resolved.host;
  return resolved.endpoint;
}

export interface AddHostModalProps {
  visible: boolean;
  onClose: () => void;
  onCancel?: () => void;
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

export function AddHostModal({ visible, onClose, onCancel, onSaved }: AddHostModalProps) {
  const theme = useThemeObject();
  const { t } = useTranslation();
  const daemons = useHosts();
  const hostMutations = useHostMutations();
  const { probeAndUpsertConnection, probeAndUpsertDirectConnection, upsertRelayConnection } =
    hostMutations;

  const [input, setInput] = useState<DirectConnectionInput>(() => openDirectConnection());
  const [isPasswordVisible, setIsPasswordVisible] = useState(false);
  const [isSaving, setIsSaving] = useState(false);
  const [errorMessage, setErrorMessage] = useState("");
  const [refusalPresentation, setRefusalPresentation] = useState<HostRefusalPresentation | null>(
    null,
  );
  const { confirmOffer, resetOfferConfirmation } = useOfferConfirmation();

  const clearFailures = useCallback(() => {
    setErrorMessage("");
    setRefusalPresentation(null);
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
  const directConnectionLabels = useMemo<DirectConnectionLabels>(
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
      unableToConnect: t("pairing.direct.errors.unableToConnect"),
    }),
    [t],
  );
  const header = useMemo<SheetHeader>(() => ({ title: t("pairing.direct.title") }), [t]);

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

  const saveRemoteSshConnection = useCallback(
    async (resolved: Extract<DirectConnectionResolvedValue, { kind: "ssh" }>) => {
      const connection = createRemoteSshHostConnection({
        host: resolved.host,
        ...(resolved.sshPort !== undefined ? { sshPort: resolved.sshPort } : {}),
        ...(resolved.daemonPort !== undefined ? { daemonPort: resolved.daemonPort } : {}),
      });
      const { profile, serverId, hostname } = await probeAndUpsertConnection({
        connection,
        ...(resolved.password ? { password: resolved.password } : {}),
      });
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

  const executeResolvedSave = useCallback(
    async (
      resolved: Extract<ReturnType<typeof resolveDirectConnectionResult>, { ok: true }>["value"],
    ) => {
      if (resolved.kind === "offer") {
        const parsedOffer = parsePairingOfferUrl(resolved.offerUrl);
        if (!parsedOffer.ok) {
          setErrorMessage(directConnectionLabels.invalidConnection);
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
        const isNewHost = !daemons.some((daemon) => daemon.serverId === resolved.serverId);
        if (resolved.invite) {
          const offer = {
            v: 2 as const,
            serverId: resolved.serverId,
            daemonPublicKeyB64: resolved.daemonPublicKeyB64,
            relay: { endpoint: resolved.relayEndpoint, useTls: resolved.useTls },
            invite: resolved.invite,
          };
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
          ...(resolved.password ? { password: resolved.password } : {}),
        });
        onSaved?.({ profile, serverId: resolved.serverId, hostname: profile.label, isNewHost });
        handleClose();
        return;
      }

      if (resolved.kind === "socket" || resolved.kind === "pipe") {
        await saveLocalConnection(resolved);
        return;
      }
      if (resolved.kind === "ssh") {
        await saveRemoteSshConnection(resolved);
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
      saveRemoteSshConnection,
      upsertRelayConnection,
    ],
  );

  const handleSave = useCallback(async () => {
    if (isSaving) return;

    const resolution = resolveDirectConnectionResult(input);
    if (!resolution.ok) {
      let copy = directConnectionLabels.invalidConnection;
      if (resolution.error === "host_required") {
        copy = directConnectionLabels.hostRequired;
      } else if (resolution.error === "invalid_port") {
        copy = directConnectionLabels.invalidPort;
      }
      setErrorMessage(copy);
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
      let endpointLabel = "";
      if (resolved.kind === "tcp") {
        endpointLabel = resolved.endpoint;
      } else if (resolved.kind === "socket" || resolved.kind === "pipe") {
        endpointLabel = resolved.path;
      } else if (resolved.kind === "ssh") {
        endpointLabel = resolved.host;
      } else if (resolved.kind === "relay") {
        endpointLabel = resolved.relayEndpoint;
      } else {
        endpointLabel = resolved.offerUrl;
      }
      const {
        title,
        detail,
        raw: rawDetail,
      } = buildConnectionFailureCopy({
        endpoint: endpointLabel,
        error,
        labels: directConnectionLabels,
      });
      let combined = title;
      if (rawDetail && detail && rawDetail !== detail) {
        combined = `${title}\n${detail}\n${t("pairing.direct.errors.details", {
          detail: rawDetail,
        })}`;
      } else if (detail) {
        combined = `${title}\n${detail}`;
      }
      setErrorMessage(combined);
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

  return (
    <AdaptiveModalSheet
      visible={visible}
      onClose={handleClose}
      header={header}
      testID="add-host-modal"
    >
      <div className="flex flex-col gap-4">
        <div className="flex items-center justify-between gap-3">
          <span className="text-sm text-muted-foreground">{t("pairing.direct.helper")}</span>
          <Tabs value={input.type} onValueChange={handleModeChange} data-testid="direct-mode">
            <TabsList className="h-7">
              <TabsTrigger
                value="form"
                disabled={!formSwitchAllowed || isSaving}
                title={!formSwitchAllowed ? t("pairing.direct.modes.uriOnlyLink") : undefined}
                className="px-2.5 py-0.5 text-xs"
                data-testid="direct-mode-form"
              >
                {t("pairing.direct.modes.form")}
              </TabsTrigger>
              <TabsTrigger
                value="uri"
                disabled={isSaving}
                className="px-2.5 py-0.5 text-xs"
                data-testid="direct-mode-uri"
              >
                {t("pairing.direct.modes.uri")}
              </TabsTrigger>
            </TabsList>
          </Tabs>
        </div>

        {input.type === "form" ? (
          <>
            <div className="grid grid-cols-[1fr_110px] gap-3">
              <div className="flex flex-col gap-2">
                <label className={LABEL} htmlFor="direct-host-input">
                  {t("pairing.direct.fields.host")}
                </label>
                <Input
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
              <InputGroup>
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
          </>
        ) : (
          <>
            <div className="flex flex-col gap-2">
              <label className={LABEL} htmlFor="direct-host-uri-input">
                {t("pairing.direct.fields.connectionUri")}
              </label>
              <Input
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
                <InputGroup>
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
          </>
        )}

        {errorMessage ? (
          <span
            className="whitespace-pre-line text-sm leading-[normal] text-destructive"
            data-testid="direct-error"
          >
            {errorMessage}
          </span>
        ) : null}
        {refusalPresentation ? (
          <HostRefusalInlineAlert presentation={refusalPresentation} testID="direct-host-refusal" />
        ) : null}

        <div className="mt-2 flex flex-row gap-3">
          <Button
            className="flex-1"
            variant="secondary"
            onClick={handleCancel}
            disabled={isSaving}
            data-testid="direct-cancel"
          >
            {t("pairing.direct.actions.cancel")}
          </Button>
          <Button
            className="flex-1"
            variant="default"
            onClick={handleConnectClick}
            data-testid="direct-host-submit"
            disabled={isSaving}
          >
            {connectIcon}
            {isSaving
              ? t("pairing.direct.actions.connecting")
              : t("pairing.direct.actions.connect")}
          </Button>
        </div>
      </div>
    </AdaptiveModalSheet>
  );
}
