import { useCallback, useEffect, useState } from "react";
import { replaceEqualDeep } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import { SettingsCard, SettingsRow, SettingsSection } from "@/components/settings";
import type {
  ProviderInstallation,
  ProviderInstallationCheck,
  ProviderInstallationOperation,
} from "@/protocol/generated/domains/agent-payloads.gen";
import { canManageDaemon } from "@/devices/access-model";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import type { MutableDaemonConfig } from "@/protocol/messages";
import {
  getHostRuntimeStore,
  isHostRuntimeConnected,
  useHostRuntimeSnapshot,
} from "@/runtime/host-runtime";
import { useSessionStore } from "@/stores/session-store";
import { Alert, AlertDescription } from "@/ui/alert";
import { Button } from "@/ui/button";
import { FieldError } from "@/ui/field";
import { useInstallation, type InstallationTarget } from "./use-installation";

interface InstallationSectionProps {
  serverId: string;
  provider: string;
  enabled: boolean;
}

function installedLabel(
  t: TFunction,
  installed: ProviderInstallation | undefined,
  failed: boolean,
) {
  if (!installed)
    return t(
      failed
        ? "settings.providers.installation.checkFailed"
        : "settings.providers.installation.checking",
    );
  switch (installed.status) {
    case "installed":
      return installed.version
        ? t("settings.providers.installation.installedVersion", { version: installed.version })
        : t("settings.providers.installation.installedUnknownVersion");
    case "not_installed":
      return t("settings.providers.installation.notInstalled");
    case "unsupported":
      return t("settings.providers.installation.unsupported");
    case "error":
      return t("settings.providers.installation.checkFailed");
  }
}
function checkedLabel(
  t: TFunction,
  check: ProviderInstallationCheck | undefined,
  version: string | undefined,
  failed: boolean,
) {
  if (!check)
    return t(
      failed
        ? "settings.providers.installation.checkFailed"
        : "settings.providers.installation.checkingUpdates",
    );
  switch (check.status) {
    case "available":
      return t("settings.providers.installation.updateAvailable", {
        current: version,
        latest: check.versions.join(", "),
      });
    case "current":
      return t("settings.providers.installation.upToDate", { version });
    case "unknown":
      return t("settings.providers.installation.inconclusive");
    case "unsupported":
      return t("settings.providers.installation.checkUnsupported");
    case "error":
      return t("settings.providers.installation.checkFailed");
  }
}
function readErrors(read: ReturnType<typeof useInstallation>) {
  return [
    read.inspection.error?.message,
    read.checks.error?.message,
    read.operation.error?.message,
    read.refresh.error?.message,
    read.update.error?.message,
    read.cancel.error?.message,
    read.inspection.data?.message,
    read.checks.data?.message,
  ]
    .filter(Boolean)
    .join("\n");
}

// Compare the saved launch inputs, including inherited settings, without putting
// command arguments or environment values into a query key. The daemon resolves them.
function savedLaunchInputs(config: MutableDaemonConfig, provider: string) {
  const entries: unknown[] = [];
  const visited = new Set<string>();
  let id = provider;
  while (id && !visited.has(id)) {
    visited.add(id);
    const entry = config.providers?.[id];
    const { extends: parent, enabled, command, env, unsetEnv, options, params } = entry ?? {};
    entries.push([
      id,
      entry !== undefined,
      parent,
      enabled,
      command,
      env,
      unsetEnv,
      options ?? params,
    ]);
    id = typeof parent === "string" ? parent.trim() : "";
  }
  return [
    config.providerUpdateChecks === false,
    config.providerCredentials?.[provider],
    ...entries,
  ];
}

export function ProviderInstallationSection({
  serverId,
  provider,
  enabled,
}: InstallationSectionProps) {
  const { t } = useTranslation();
  const host = useHostRuntimeSnapshot(serverId);
  const info = useSessionStore((state) => state.sessions[serverId]?.serverInfo ?? null);
  const retryConnection = useCallback(() => {
    void getHostRuntimeStore().runProbeCycleNow(serverId);
  }, [serverId]);
  if (!enabled || !info || (info.permissions && !info.permissions.includes("daemon.read"))) {
    return null;
  }
  const connection = host?.daemonConnection;
  if (!connection || !isHostRuntimeConnected(host)) {
    return (
      <InstallationReadState
        label={t("workspace.terminal.hostDisconnected")}
        retry={retryConnection}
      />
    );
  }
  const canManage = canManageDaemon(info.permissions);
  return (
    <SavedInstallation
      key={JSON.stringify([serverId, provider, host?.connectionEpoch, canManage])}
      serverId={serverId}
      provider={provider}
      connection={connection}
      canManage={canManage}
    />
  );
}

function InstallationReadState({ label, retry }: { label: string; retry?: () => void }) {
  const { t } = useTranslation();
  return (
    <SettingsSection title={t("settings.providers.installation.title")}>
      <SettingsCard testID="provider-installation">
        <SettingsRow label={label}>
          {retry ? (
            <Button variant="ghost" size="sm" onClick={retry}>
              {t("settings.providers.installation.retry")}
            </Button>
          ) : null}
        </SettingsRow>
      </SettingsCard>
    </SettingsSection>
  );
}

function SavedInstallation(props: InstallationTarget) {
  const { t } = useTranslation();
  const { config, readError, isFetching, refetchConfig } = useDaemonConfig(props.serverId);
  const inputs = config ? savedLaunchInputs(config, props.provider) : null;
  const [scope, setScope] = useState({ inputs, connection: props.connection, revision: 0 });
  if (
    replaceEqualDeep(scope.inputs, inputs) !== scope.inputs ||
    scope.connection !== props.connection
  ) {
    setScope({ inputs, connection: props.connection, revision: scope.revision + 1 });
  }
  const [lastRunningId, setLastRunningId] = useState<string | null>(null);
  const observe = useCallback((current: ProviderInstallationOperation) => {
    setLastRunningId(current.status === "running" ? current.id : null);
  }, []);
  const clear = useCallback((id: string) => {
    setLastRunningId((current) => (current === id ? null : current));
  }, []);
  if (config?.providers?.[props.provider]?.enabled === false) return null;
  if (!config || readError || (isFetching && scope.revision === 0)) {
    return (
      <InstallationReadState
        label={t(
          readError
            ? "settings.providers.installation.checkFailed"
            : "settings.providers.installation.checking",
        )}
        retry={readError && !isFetching ? refetchConfig : undefined}
      />
    );
  }
  return (
    <InstallationDetails
      key={scope.revision}
      {...props}
      lastRunningId={lastRunningId}
      onObserved={observe}
      onPreviousCancel={clear}
    />
  );
}

function InstallationDetails(
  props: InstallationTarget & {
    lastRunningId: string | null;
    onObserved: (operation: ProviderInstallationOperation) => void;
    onPreviousCancel: (id: string) => void;
  },
) {
  const { t } = useTranslation();
  const read = useInstallation(props);
  const { inspection, checks, operation, refresh, update, cancel } = read;
  const refreshMutation = refresh.mutate;
  const updateMutation = update.mutate;
  const cancelMutation = cancel.mutate;
  const refreshClick = useCallback(() => refreshMutation(), [refreshMutation]);
  const updateClick = useCallback(() => updateMutation(), [updateMutation]);
  const installed = inspection.data;
  const current = operation.data;
  const running = current?.status === "running";
  const { canManage, lastRunningId, onObserved, onPreviousCancel } = props;
  const previousId = operation.isSuccess && current === null ? lastRunningId : null;
  const currentId = current?.id;
  useEffect(() => {
    if (canManage && current && operation.isSuccess) onObserved(current);
  }, [canManage, current, onObserved, operation.isSuccess]);
  const cancelClick = useCallback(() => {
    if (currentId) cancelMutation(currentId);
  }, [cancelMutation, currentId]);
  const busy = running || update.isPending;
  const updateDisabled = busy || cancel.isPending || !operation.isSuccess;
  const errors = readErrors(read);
  const status = installedLabel(t, installed, inspection.isError);
  const updateStatus = checkedLabel(t, checks.data, installed?.version, checks.isError);
  return (
    <SettingsSection title={t("settings.providers.installation.title")}>
      <SettingsCard testID="provider-installation">
        <SettingsRow label={status}>
          <Button
            variant="ghost"
            size="sm"
            disabled={refresh.isPending}
            onClick={refreshClick}
            data-testid="provider-installation-refresh"
          >
            {t("settings.providers.installation.retry")}
          </Button>
        </SettingsRow>
        {installed?.status === "installed" ? (
          <SettingsRow label={updateStatus}>
            {installed.canUpdate && props.canManage ? (
              <Button
                variant="outline"
                size="sm"
                disabled={updateDisabled}
                onClick={updateClick}
                data-testid="provider-installation-update"
              >
                {busy
                  ? t("settings.providers.installation.updating")
                  : t("settings.providers.installation.update")}
              </Button>
            ) : null}
          </SettingsRow>
        ) : null}
        {installed ? <InstallationLink installed={installed} /> : null}
        {errors ? <FieldError className="px-4 pb-3 text-xs">{errors}</FieldError> : null}
        {current && !update.isPending ? (
          <UpdateOperation
            current={current}
            cancelling={cancel.isPending}
            cancel={props.canManage ? cancelClick : undefined}
          />
        ) : null}
        {previousId ? (
          <PreviousUpdate id={previousId} cancel={cancel} onCancelled={onPreviousCancel} />
        ) : null}
      </SettingsCard>
    </SettingsSection>
  );
}
function PreviousUpdate({
  id,
  cancel,
  onCancelled,
}: {
  id: string;
  cancel: ReturnType<typeof useInstallation>["cancel"];
  onCancelled: (id: string) => void;
}) {
  const { t } = useTranslation();
  const mutate = cancel.mutate;
  const click = useCallback(() => {
    mutate(id, { onSuccess: () => onCancelled(id) });
  }, [id, mutate, onCancelled]);
  return (
    <SettingsRow
      label={t("settings.providers.installation.previousLaunch", {
        defaultValue: "Previous saved command",
      })}
    >
      <Button size="sm" variant="ghost" disabled={cancel.isPending} onClick={click}>
        {t("settings.providers.installation.cancel")}
      </Button>
    </SettingsRow>
  );
}

function InstallationLink({ installed }: { installed: ProviderInstallation }) {
  const { t } = useTranslation();
  const missing = installed.status === "not_installed";
  const link = missing ? installed.installUrl : installed.updateUrl;
  if (!link) return null;
  const label = missing
    ? t("settings.providers.installation.install")
    : t("settings.providers.installation.updateGuide");
  return (
    <div className="px-4 pb-3">
      <Button asChild variant="link" size="sm">
        <a href={link} target="_blank" rel="noreferrer">
          {label}
        </a>
      </Button>
    </div>
  );
}
interface UpdateOperationProps {
  current: ProviderInstallationOperation;
  cancelling: boolean;
  cancel?: () => void;
}
function UpdateOperation({ current, cancelling, cancel }: UpdateOperationProps) {
  const { t } = useTranslation();
  const hint =
    current.restartScope === "opencode_server"
      ? t("settings.providers.installation.restartOpenCode")
      : t("settings.providers.installation.newAgents");
  return (
    <div className="space-y-2 px-4 pb-3" data-testid="provider-installation-operation">
      <div className="flex items-center justify-between gap-2">
        <span className="text-xs" role="status">
          {t(`settings.providers.installation.operation.${current.status}`)}
        </span>
        {current.status === "running" && cancel ? (
          <Button size="sm" variant="ghost" disabled={cancelling} onClick={cancel}>
            {t("settings.providers.installation.cancel")}
          </Button>
        ) : null}
      </div>
      {current.message ? <FieldError className="text-xs">{current.message}</FieldError> : null}
      {current.status === "succeeded" ? (
        <p className="text-xs text-muted-foreground">{hint}</p>
      ) : null}
      {current.output ? (
        <Alert className="min-w-0 px-3 py-2">
          <AlertDescription>
            <pre className="max-h-48 overflow-auto whitespace-pre-wrap break-all font-mono text-xs select-text">
              {current.output}
            </pre>
          </AlertDescription>
        </Alert>
      ) : null}
      {current.truncated ? (
        <p className="text-xs text-muted-foreground">
          {t("settings.providers.installation.truncated")}
        </p>
      ) : null}
    </div>
  );
}
