import { useCallback, useMemo, useState, type ReactNode } from "react";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { CircleAlert } from "lucide-react";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { SettingsAddRow, SettingsCard, SettingsRow } from "@/components/settings";
import { Alert, AlertDescription, AlertTitle } from "@/ui/alert";
import { Badge } from "@/ui/badge";
import { Button } from "@/ui/button";
import { Empty, EmptyHeader, EmptyTitle } from "@/ui/empty";
import { Switch } from "@/ui/switch";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { confirmDialog } from "@/utils/confirm-dialog";
import { toErrorMessage } from "@/lib/error-messages";
import { formatMessageTimestamp } from "@/lib/time";
import {
  createOfficialRelayEndpoint,
  isOfficialRelayEndpoint,
  OVERRIDE_RELAY_ENDPOINT_ID,
  relayEndpointNeedsHttpsWarning,
} from "@/hosts/relay-endpoints";
import {
  relayEndpointFallbackStatus,
  relayEndpointIsConnected,
  relayEndpointStatusPresentation,
} from "@/hosts/relay-status";
import type { RelayEndpoint, RelayEndpointState } from "@/protocol/messages";
import { RelayEndpointFormSheet } from "@/settings/relay-endpoint-form";

export interface ApplyEndpointsResult {
  ok: boolean;
  error: string | null;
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

function endpointAddressKey(value: string): string {
  return value.trim().toLowerCase();
}

function RelayStatusBadge({
  endpointId,
  state,
}: {
  endpointId: string;
  state: RelayEndpointState;
}) {
  const { t } = useTranslation();
  const presentation = relayEndpointStatusPresentation(state.status);
  return (
    <Badge
      variant="secondary"
      className={presentation.className}
      data-testid={`relay-endpoint-status-${endpointId}`}
    >
      {t(presentation.labelKey)}
    </Badge>
  );
}

function endpointStatusDetails(state: RelayEndpointState, t: TFunction): ReactNode {
  const connectedSince = state.connectedSince;
  return (
    <div className="flex flex-col gap-1">
      {state.lastError ? (
        <span
          role="alert"
          className="text-xs leading-[normal] text-destructive"
          data-testid={`relay-endpoint-last-error-${state.id}`}
        >
          {t("settings.host.relay.endpoints.lastError", { message: state.lastError })}
        </span>
      ) : null}
      {relayEndpointIsConnected(state.status) && connectedSince ? (
        <span
          className="text-xs leading-[normal] text-muted-foreground"
          data-testid={`relay-endpoint-connected-since-${state.id}`}
        >
          {t("settings.host.relay.endpoints.connectedSince", {
            time: formatMessageTimestamp(new Date(connectedSince)),
          })}
        </span>
      ) : null}
    </div>
  );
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
  const status = live?.status ?? relayEndpointFallbackStatus(endpoint.enabled);
  const statusState = useMemo<RelayEndpointState>(
    () =>
      live ?? {
        ...endpoint,
        status,
        lastError: null,
        connectedSince: null,
      },
    [endpoint, live, status],
  );
  const handleCheckedChange = useCallback(
    (checked: boolean) => onToggle(endpoint, checked),
    [endpoint, onToggle],
  );
  const handleEdit = useCallback(() => onEdit(endpoint), [endpoint, onEdit]);
  const handleRemove = useCallback(() => onRemove(endpoint), [endpoint, onRemove]);
  const labelAccessory = useMemo(
    () => <RelayStatusBadge endpointId={endpoint.id} state={statusState} />,
    [endpoint.id, statusState],
  );
  const hint = useMemo(
    () => (
      <div className="flex flex-col gap-1">
        <span data-testid={`relay-endpoint-address-${endpoint.id}`}>
          {`${endpoint.useTls ? "wss" : "ws"}://${endpoint.address}`}
        </span>
        {relayEndpointNeedsHttpsWarning(endpoint) ? (
          <span
            className="text-xs leading-[normal] text-status-warning"
            data-testid={`relay-endpoint-insecure-warning-${endpoint.id}`}
          >
            {t("settings.host.relay.endpoints.insecureWarning")}
          </span>
        ) : null}
        {endpoint.internalAddress ? (
          <span data-testid={`relay-endpoint-internal-${endpoint.id}`}>
            {t("settings.host.relay.endpoints.internalAddress", {
              address: `${endpoint.internalUseTls ? "wss" : "ws"}://${endpoint.internalAddress}`,
            })}
          </span>
        ) : null}
        {endpointStatusDetails(statusState, t)}
      </div>
    ),
    [endpoint, statusState, t],
  );

  return (
    <SettingsRow
      label={endpoint.label}
      labelAccessory={labelAccessory}
      hint={hint}
      testID={`relay-endpoint-row-${endpoint.id}`}
    >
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
    </SettingsRow>
  );
}

function RelayOverrideRow({ state }: { state: RelayEndpointState }) {
  const { t } = useTranslation();
  const label = state.label.trim() || state.address;
  const labelAccessory = useMemo(
    () => (
      <span className="flex items-center gap-1.5">
        <RelayStatusBadge endpointId={state.id} state={state} />
        <Badge variant="outline">{t("settings.host.relay.endpoints.override")}</Badge>
      </span>
    ),
    [state, t],
  );
  const hint = useMemo(
    () => (
      <div className="flex flex-col gap-1">
        <span data-testid={`relay-endpoint-address-${state.id}`}>
          {`${state.useTls ? "wss" : "ws"}://${state.address}`}
        </span>
        {endpointStatusDetails(state, t)}
      </div>
    ),
    [state, t],
  );
  return (
    <SettingsRow
      label={label}
      labelAccessory={labelAccessory}
      hint={hint}
      testID={`relay-endpoint-row-${state.id}`}
    />
  );
}

export function RelayEndpointsSection({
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
    async (next: RelayEndpoint[]): Promise<ApplyEndpointsResult> => {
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

  const hasOfficialEndpoint = endpoints.some(isOfficialRelayEndpoint);
  const handleAddOfficial = useCallback(() => {
    void applyEndpoints([...endpoints, createOfficialRelayEndpoint(false)]);
  }, [applyEndpoints, endpoints]);

  const persistedIds = new Set(endpoints.map((endpoint) => endpoint.id));
  const overrideStates = Array.from(statusById.values()).filter(
    (state) => state.id === OVERRIDE_RELAY_ENDPOINT_ID && !persistedIds.has(state.id),
  );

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
      <SettingsCard testID="host-relay-endpoints-card">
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
        {overrideStates.map((state) => (
          <RelayOverrideRow key={state.id} state={state} />
        ))}
        {endpoints.length === 0 && overrideStates.length === 0 ? (
          <Empty className="border-0" data-testid="host-relay-endpoints-empty">
            <EmptyHeader>
              <EmptyTitle>{t("settings.host.relay.endpoints.empty")}</EmptyTitle>
            </EmptyHeader>
          </Empty>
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
      </SettingsCard>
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
