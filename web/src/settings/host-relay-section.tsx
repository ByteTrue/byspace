import { useCallback, useMemo, useState, type ChangeEvent, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { CircleAlert, RotateCw } from "lucide-react";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { SettingsAddRow } from "@/components/settings";
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/ui/alert";
import { Badge } from "@/ui/badge";
import { Button } from "@/ui/button";
import { Field, FieldError, FieldLabel } from "@/ui/field";
import { Input } from "@/ui/input";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/ui/item";
import { Spinner } from "@/ui/spinner";
import { Switch } from "@/ui/switch";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { useFetchQuery } from "@/data/query";
import { daemonPairingOfferQueryKey } from "@/data/daemon-pairing";
import { daemonRelayStatusQueryKey } from "@/data/daemon-relay";
import { useHostRuntimeConnection, useHostRuntimeSnapshot } from "@/runtime/host-runtime";
import { useSessionStore } from "@/stores/session-store";
import { canManageAccess, canManageDaemon } from "@/devices/access-model";
import { confirmDialog } from "@/utils/confirm-dialog";
import { toErrorMessage } from "@/lib/error-messages";
import { formatMessageTimestamp } from "@/lib/time";
import { PairingOfferCard } from "@/hosts/pairing-offer-card";
import { DaemonConfigGate } from "@/settings/daemon-config-gate";
import {
  createOfficialRelayEndpoint,
  OFFICIAL_RELAY_ENDPOINT,
  OFFICIAL_RELAY_ENDPOINT_ID,
  relayEndpointNeedsHttpsWarning,
  relayEndpointStatusLabelKey,
} from "@/protocol/relay-endpoints";
import type { DaemonPairingOffer, RelayEndpoint, RelayEndpointState } from "@/protocol/messages";
import { RelayEndpointFormSheet } from "@/settings/relay-endpoint-form";

export function HostRelayPage({ serverId }: { serverId: string }) {
  return (
    <div className="flex flex-col">
      <DaemonConfigGate serverId={serverId}>
        <HostRelaySettings serverId={serverId} />
      </DaemonConfigGate>
    </div>
  );
}

function endpointAddressKey(value: string): string {
  return value.trim().toLowerCase();
}

function statusBadgeClass(status: RelayEndpointState["status"]): string | undefined {
  switch (status) {
    case "connected":
      return "text-status-success";
    case "error":
      return "text-status-danger";
    case "reconnecting":
      return "text-status-warning";
    default:
      return undefined;
  }
}

interface InUsePromptCopy {
  messageKey: string;
  confirmKey: string;
}

function inUsePromptCopy(action: "edit" | "disable" | "remove"): InUsePromptCopy {
  switch (action) {
    case "edit":
      return {
        messageKey: "settings.host.relay.inUse.editMessage",
        confirmKey: "settings.host.relay.inUse.save",
      };
    case "disable":
      return {
        messageKey: "settings.host.relay.inUse.disableMessage",
        confirmKey: "settings.host.relay.inUse.disable",
      };
    case "remove":
      return {
        messageKey: "settings.host.relay.inUse.removeMessage",
        confirmKey: "settings.host.relay.inUse.remove",
      };
  }
}

function RelayEndpointRow({
  endpoint,
  live,
  canManage,
  isSaving,
  onToggle,
  onEdit,
  onRemove,
}: {
  endpoint: RelayEndpoint;
  live: RelayEndpointState | undefined;
  canManage: boolean;
  isSaving: boolean;
  onToggle: (endpoint: RelayEndpoint, enabled: boolean) => void;
  onEdit: (endpoint: RelayEndpoint) => void;
  onRemove: (endpoint: RelayEndpoint) => void;
}) {
  const { t } = useTranslation();
  const status = live?.status ?? (endpoint.enabled ? "reconnecting" : "disabled");
  const connectedSince = live?.connectedSince ?? null;
  const handleCheckedChange = useCallback(
    (checked: boolean) => onToggle(endpoint, checked),
    [endpoint, onToggle],
  );
  const handleEdit = useCallback(() => onEdit(endpoint), [endpoint, onEdit]);
  const handleRemove = useCallback(() => onRemove(endpoint), [endpoint, onRemove]);

  return (
    <Item variant="outline" data-testid={`relay-endpoint-row-${endpoint.id}`}>
      <ItemContent>
        <div className="flex flex-row items-center gap-2">
          <ItemTitle>{endpoint.label}</ItemTitle>
          <Badge
            variant="secondary"
            className={statusBadgeClass(status)}
            data-testid={`relay-endpoint-status-${endpoint.id}`}
          >
            {t(relayEndpointStatusLabelKey(status))}
          </Badge>
        </div>
        <ItemDescription data-testid={`relay-endpoint-address-${endpoint.id}`}>
          {`${endpoint.useTls ? "wss" : "ws"}://${endpoint.address}`}
        </ItemDescription>
        {relayEndpointNeedsHttpsWarning(endpoint) ? (
          <span
            className="text-xs leading-[normal] text-status-warning"
            data-testid={`relay-endpoint-insecure-warning-${endpoint.id}`}
          >
            {t("settings.host.relay.endpoints.insecureWarning")}
          </span>
        ) : null}
        {endpoint.internalAddress ? (
          <ItemDescription data-testid={`relay-endpoint-internal-${endpoint.id}`}>
            {t("settings.host.relay.endpoints.internalAddress", {
              address: `${endpoint.internalUseTls ? "wss" : "ws"}://${endpoint.internalAddress}`,
            })}
          </ItemDescription>
        ) : null}
        {live?.lastError ? (
          <span
            role="alert"
            className="text-xs leading-[normal] text-destructive"
            data-testid={`relay-endpoint-last-error-${endpoint.id}`}
          >
            {t("settings.host.relay.endpoints.lastError", { message: live.lastError })}
          </span>
        ) : null}
        {status === "connected" && connectedSince ? (
          <span
            className="text-xs leading-[normal] text-muted-foreground"
            data-testid={`relay-endpoint-connected-since-${endpoint.id}`}
          >
            {t("settings.host.relay.endpoints.connectedSince", {
              time: formatMessageTimestamp(new Date(connectedSince)),
            })}
          </span>
        ) : null}
      </ItemContent>
      <div className="flex flex-row items-center gap-2">
        <Switch
          checked={endpoint.enabled}
          onCheckedChange={handleCheckedChange}
          disabled={!canManage || isSaving}
          aria-label={t("settings.host.relay.endpoints.toggleLabel", {
            label: endpoint.label,
          })}
          data-testid={`relay-endpoint-toggle-${endpoint.id}`}
        />
        <Button
          variant="outline"
          size="sm"
          onClick={handleEdit}
          disabled={!canManage || isSaving}
          data-testid={`relay-endpoint-edit-${endpoint.id}`}
        >
          {t("settings.host.relay.endpoints.edit")}
        </Button>
        <Button
          variant="outline"
          size="sm"
          onClick={handleRemove}
          disabled={!canManage || isSaving}
          data-testid={`relay-endpoint-remove-${endpoint.id}`}
        >
          {t("settings.host.relay.endpoints.remove")}
        </Button>
      </div>
    </Item>
  );
}

function RelayEndpointsSection({
  serverId,
  endpoints,
  statusById,
  canManage,
  activeRelayEndpoint,
  onChanged,
}: {
  serverId: string;
  endpoints: readonly RelayEndpoint[];
  statusById: ReadonlyMap<string, RelayEndpointState>;
  canManage: boolean;
  activeRelayEndpoint: string | null;
  onChanged: () => Promise<void>;
}) {
  const { t } = useTranslation();
  const { patchConfig } = useDaemonConfig(serverId);
  const [formEndpoint, setFormEndpoint] = useState<RelayEndpoint | null | undefined>(undefined);
  const [isSaving, setIsSaving] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);
  const [formError, setFormError] = useState<string | null>(null);

  const isEndpointInUse = useCallback(
    (endpoint: RelayEndpoint) =>
      activeRelayEndpoint !== null && endpointAddressKey(endpoint.address) === activeRelayEndpoint,
    [activeRelayEndpoint],
  );

  const confirmInUse = useCallback(
    async (endpoint: RelayEndpoint, action: "edit" | "disable" | "remove") => {
      if (!isEndpointInUse(endpoint)) return true;
      const copy = inUsePromptCopy(action);
      return confirmDialog({
        title: t("settings.host.relay.inUse.title"),
        message: t(copy.messageKey, { label: endpoint.label }),
        confirmLabel: t(copy.confirmKey),
        cancelLabel: t("common.actions.cancel"),
        destructive: action === "remove",
      });
    },
    [isEndpointInUse, t],
  );

  const applyEndpoints = useCallback(
    async (next: RelayEndpoint[]): Promise<{ ok: boolean; error: string | null }> => {
      setIsSaving(true);
      setSaveError(null);
      try {
        await patchConfig({ relayEndpoints: next });
        await onChanged();
        return { ok: true, error: null };
      } catch (error) {
        const message = toErrorMessage(error);
        setSaveError(message);
        return { ok: false, error: message };
      } finally {
        setIsSaving(false);
      }
    },
    [onChanged, patchConfig],
  );

  const handleToggle = useCallback(
    (endpoint: RelayEndpoint, enabled: boolean) => {
      void (async () => {
        if (!enabled && !(await confirmInUse(endpoint, "disable"))) return;
        const next = endpoints.map((candidate) =>
          candidate.id === endpoint.id ? { ...candidate, enabled } : candidate,
        );
        await applyEndpoints(next);
      })();
    },
    [applyEndpoints, confirmInUse, endpoints],
  );

  const openAddForm = useCallback(() => {
    setFormError(null);
    setSaveError(null);
    setFormEndpoint(null);
  }, []);
  const openEditForm = useCallback((endpoint: RelayEndpoint) => {
    setFormError(null);
    setSaveError(null);
    setFormEndpoint(endpoint);
  }, []);
  const closeForm = useCallback(() => {
    if (isSaving) return;
    setFormEndpoint(undefined);
    setFormError(null);
  }, [isSaving]);

  const handleSaveEndpoint = useCallback(
    (nextEndpoint: RelayEndpoint) => {
      void (async () => {
        const existing = endpoints.find((candidate) => candidate.id === nextEndpoint.id);
        if (existing && !(await confirmInUse(existing, "edit"))) return;
        setFormError(null);
        const next = existing
          ? endpoints.map((candidate) =>
              candidate.id === nextEndpoint.id ? nextEndpoint : candidate,
            )
          : [...endpoints, nextEndpoint];
        const result = await applyEndpoints(next);
        if (result.ok) {
          setFormEndpoint(undefined);
        } else {
          setFormError(result.error);
        }
      })();
    },
    [applyEndpoints, confirmInUse, endpoints],
  );

  const handleRemove = useCallback(
    (endpoint: RelayEndpoint) => {
      void (async () => {
        const confirmed = isEndpointInUse(endpoint)
          ? await confirmInUse(endpoint, "remove")
          : await confirmDialog({
              title: t("settings.host.relay.removeConfirm.title"),
              message: t("settings.host.relay.removeConfirm.message", { label: endpoint.label }),
              confirmLabel: t("settings.host.relay.removeConfirm.action"),
              cancelLabel: t("common.actions.cancel"),
              destructive: true,
            });
        if (!confirmed) return;
        await applyEndpoints(endpoints.filter((candidate) => candidate.id !== endpoint.id));
      })();
    },
    [applyEndpoints, confirmInUse, endpoints, isEndpointInUse, t],
  );

  const hasOfficialEndpoint = endpoints.some(
    (endpoint) =>
      endpoint.id === OFFICIAL_RELAY_ENDPOINT_ID || endpoint.address === OFFICIAL_RELAY_ENDPOINT,
  );
  const handleAddOfficial = useCallback(() => {
    void applyEndpoints([...endpoints, createOfficialRelayEndpoint(false)]);
  }, [applyEndpoints, endpoints]);

  return (
    <SettingsSection
      title={t("settings.host.relay.endpoints.sectionTitle")}
      info={t("settings.host.relay.endpoints.sectionInfo")}
      testID="host-relay-endpoints-section"
    >
      {!canManage ? (
        <span
          className="text-sm leading-[normal] text-muted-foreground"
          data-testid="host-relay-manage-permission"
        >
          {t("settings.host.relay.permission.manage")}
        </span>
      ) : null}
      {saveError && formEndpoint === undefined ? (
        <Alert variant="destructive" data-testid="host-relay-save-error">
          <CircleAlert />
          <AlertTitle>{t("settings.host.relay.errors.saveTitle")}</AlertTitle>
          <AlertDescription>{saveError}</AlertDescription>
        </Alert>
      ) : null}
      <ItemGroup data-testid="host-relay-endpoints-card">
        {endpoints.map((endpoint) => (
          <RelayEndpointRow
            key={endpoint.id}
            endpoint={endpoint}
            live={statusById.get(endpoint.id)}
            canManage={canManage}
            isSaving={isSaving}
            onToggle={handleToggle}
            onEdit={openEditForm}
            onRemove={handleRemove}
          />
        ))}
        {endpoints.length === 0 ? (
          <span
            className="px-1 text-sm leading-[normal] text-muted-foreground"
            data-testid="host-relay-endpoints-empty"
          >
            {t("settings.host.relay.endpoints.empty")}
          </span>
        ) : null}
        <SettingsAddRow
          label={t("settings.host.relay.endpoints.add")}
          onPress={openAddForm}
          disabled={!canManage || isSaving}
          testID="host-relay-add-endpoint"
        />
        {!hasOfficialEndpoint ? (
          <SettingsAddRow
            label={t("settings.host.relay.endpoints.addOfficial")}
            onPress={handleAddOfficial}
            disabled={!canManage || isSaving}
            testID="host-relay-add-official"
          />
        ) : null}
      </ItemGroup>
      {formEndpoint !== undefined ? (
        <RelayEndpointFormSheet
          key={formEndpoint?.id ?? "add"}
          endpoint={formEndpoint}
          existingEndpoints={endpoints}
          isSaving={isSaving}
          saveError={formError}
          onClose={closeForm}
          onSave={handleSaveEndpoint}
        />
      ) : null}
    </SettingsSection>
  );
}

function HostRelaySettings({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const { config, patchConfig } = useDaemonConfig(serverId);
  const connection = useHostRuntimeConnection(serverId);
  const snapshot = useHostRuntimeSnapshot(serverId);
  const serverInfo = useSessionStore((state) => state.sessions[serverId]?.serverInfo ?? null);
  const isOnline = snapshot?.connectionStatus === "online";
  const canManage = canManageDaemon(serverInfo?.permissions);
  const canViewPairing = canManageAccess(serverInfo?.permissions);

  const statusQuery = useFetchQuery({
    queryKey: daemonRelayStatusQueryKey(serverId),
    queryFn: async () => {
      if (!connection) throw new Error(t("workspace.terminal.hostDisconnected"));
      return connection.getDaemonStatus({ includeProviders: false });
    },
    enabled: Boolean(connection && isOnline),
    dataShape: "value",
    staleTimeMs: 0,
    retry: 1,
    refetchInterval: 2000,
  });

  const pairingQuery = useFetchQuery({
    queryKey: daemonPairingOfferQueryKey(serverId),
    queryFn: async () => {
      if (!connection) throw new Error(t("workspace.terminal.hostDisconnected"));
      return connection.getDaemonPairingOffer();
    },
    enabled: Boolean(connection && isOnline && canViewPairing),
    dataShape: "value",
    staleTimeMs: 0,
    retry: 1,
  });

  const endpoints = useMemo(() => config?.relayEndpoints ?? [], [config?.relayEndpoints]);
  const statusById = useMemo(() => {
    const map = new Map<string, RelayEndpointState>();
    for (const state of statusQuery.data?.relayEndpoints ?? []) {
      map.set(state.id, state);
    }
    return map;
  }, [statusQuery.data?.relayEndpoints]);

  const activeRelayEndpoint = useMemo(() => {
    const active = snapshot?.activeConnection;
    if (!active || active.type !== "relay") return null;
    return endpointAddressKey(active.endpoint);
  }, [snapshot?.activeConnection]);

  const refetchAfterPatch = useCallback(async () => {
    await statusQuery.refetch();
    if (canViewPairing) await pairingQuery.refetch();
  }, [canViewPairing, pairingQuery, statusQuery]);

  const visibleOffers = useMemo(() => {
    const offers = pairingQuery.data?.offers ?? [];
    return offers.filter((offer) =>
      endpoints.some((endpoint) => endpoint.id === offer.endpointId && endpoint.enabled),
    );
  }, [endpoints, pairingQuery.data?.offers]);

  const handleRetryPairing = useCallback(() => {
    void pairingQuery.refetch();
  }, [pairingQuery]);

  if (!config) return null;

  let pairingContent: ReactNode;
  if (!canViewPairing) {
    pairingContent = (
      <span
        className="text-sm leading-[normal] text-muted-foreground"
        data-testid="host-relay-pairing-permission"
      >
        {t("settings.host.relay.permission.pairing")}
      </span>
    );
  } else if (pairingQuery.error) {
    pairingContent = (
      <Alert variant="destructive" data-testid="host-relay-pairing-error">
        <CircleAlert />
        <AlertDescription>{pairingQuery.error.message}</AlertDescription>
        <AlertAction>
          <Button variant="outline" size="sm" onClick={handleRetryPairing}>
            <RotateCw data-icon="inline-start" />
            {t("common.actions.retry")}
          </Button>
        </AlertAction>
      </Alert>
    );
  } else if (pairingQuery.isPending) {
    pairingContent = (
      <div className="flex items-center gap-2 text-sm text-muted-foreground">
        <Spinner />
        {t("settings.host.relay.pairing.loading")}
      </div>
    );
  } else if (visibleOffers.length === 0) {
    pairingContent = (
      <span
        className="text-sm leading-[normal] text-muted-foreground"
        data-testid="host-relay-pairing-empty"
      >
        {t("settings.host.relay.pairing.empty")}
      </span>
    );
  } else {
    pairingContent = (
      <div className="flex flex-col gap-4">
        {visibleOffers.map((offer: DaemonPairingOffer) => (
          <div key={offer.endpointId} className="rounded-lg border p-4">
            <PairingOfferCard
              offer={offer}
              showLabel
              testID={`host-relay-pairing-offer-${offer.endpointId}`}
              copyTestID={`host-relay-pairing-copy-${offer.endpointId}`}
            />
          </div>
        ))}
      </div>
    );
  }

  return (
    <div className="flex flex-col" data-testid="host-relay-settings">
      <RelayEndpointsSection
        serverId={serverId}
        endpoints={endpoints}
        statusById={statusById}
        canManage={canManage}
        activeRelayEndpoint={activeRelayEndpoint}
        onChanged={refetchAfterPatch}
      />

      <WebBaseUrlSection
        canManage={canManage}
        configBaseUrl={config.app?.baseUrl ?? ""}
        patchConfig={patchConfig}
        onSaved={refetchAfterPatch}
      />

      <SettingsSection
        title={t("settings.host.relay.pairing.sectionTitle")}
        info={t("settings.host.relay.pairing.sectionInfo")}
        testID="host-relay-pairing-section"
      >
        {pairingContent}
      </SettingsSection>
    </div>
  );
}

function isValidWebBaseUrl(value: string): boolean {
  if (!value) return true;
  try {
    const parsed = new URL(value);
    return (
      (parsed.protocol === "http:" || parsed.protocol === "https:") &&
      !parsed.search &&
      !parsed.hash
    );
  } catch {
    return false;
  }
}

function WebBaseUrlSection({
  canManage,
  configBaseUrl,
  patchConfig,
  onSaved,
}: {
  canManage: boolean;
  configBaseUrl: string;
  patchConfig: ReturnType<typeof useDaemonConfig>["patchConfig"];
  onSaved: () => Promise<void>;
}) {
  const { t } = useTranslation();
  const [draft, setDraft] = useState(configBaseUrl);
  const [isSaving, setIsSaving] = useState(false);
  const [saved, setSaved] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const trimmed = draft.trim().replace(/\/+$/, "");
  const invalid = !isValidWebBaseUrl(trimmed);

  const handleChange = useCallback((event: ChangeEvent<HTMLInputElement>) => {
    setDraft(event.target.value);
    setSaved(false);
    setError(null);
  }, []);

  const handleSave = useCallback(() => {
    if (isSaving || invalid) return;
    void (async () => {
      setIsSaving(true);
      setError(null);
      setSaved(false);
      try {
        await patchConfig({ app: { baseUrl: trimmed } });
        setDraft(trimmed);
        await onSaved();
        setSaved(true);
      } catch (saveFailure) {
        setError(toErrorMessage(saveFailure));
      } finally {
        setIsSaving(false);
      }
    })();
  }, [invalid, isSaving, onSaved, patchConfig, trimmed]);

  return (
    <SettingsSection
      title={t("settings.host.relay.webBaseUrl.sectionTitle")}
      info={t("settings.host.relay.webBaseUrl.info")}
      testID="host-relay-web-base-url-section"
    >
      {error ? (
        <Alert variant="destructive" data-testid="host-relay-web-base-url-error">
          <CircleAlert />
          <AlertTitle>{t("settings.host.relay.webBaseUrl.errorTitle")}</AlertTitle>
          <AlertDescription>{error}</AlertDescription>
        </Alert>
      ) : null}
      <ItemGroup>
        <Item variant="outline">
          <ItemContent>
            <Field data-invalid={invalid ? true : undefined}>
              <FieldLabel htmlFor="host-relay-web-base-url-input">
                {t("settings.host.relay.webBaseUrl.label")}
              </FieldLabel>
              <Input
                id="host-relay-web-base-url-input"
                value={draft}
                onChange={handleChange}
                placeholder={t("settings.host.relay.webBaseUrl.placeholder")}
                aria-label={t("settings.host.relay.webBaseUrl.label")}
                data-testid="host-relay-web-base-url-input"
                disabled={!canManage}
                autoCapitalize="none"
                autoCorrect="off"
                inputMode="url"
              />
              {invalid ? (
                <FieldError>{t("settings.host.relay.webBaseUrl.invalid")}</FieldError>
              ) : null}
            </Field>
          </ItemContent>
          <div className="flex flex-row items-center gap-2">
            {saved ? (
              <span
                className="text-xs leading-[normal] text-status-success"
                data-testid="host-relay-web-base-url-saved"
              >
                {t("settings.host.relay.webBaseUrl.saved")}
              </span>
            ) : null}
            <Button
              variant="outline"
              size="sm"
              onClick={handleSave}
              disabled={!canManage || isSaving || invalid}
              data-testid="host-relay-web-base-url-save"
            >
              {isSaving
                ? t("settings.host.relay.webBaseUrl.saving")
                : t("settings.host.relay.webBaseUrl.save")}
            </Button>
          </div>
        </Item>
      </ItemGroup>
    </SettingsSection>
  );
}
