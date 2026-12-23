import { useCallback } from "react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import { SettingsCard, SettingsRow, SettingsSection } from "@/components/settings";
import type {
  ProviderInstallation,
  ProviderInstallationCheck,
  ProviderInstallationOperation,
} from "@/protocol/provider-installation";
import { Alert, AlertDescription } from "@/ui/alert";
import { Button } from "@/ui/button";
import { FieldError } from "@/ui/field";
import { useInstallation } from "./use-installation";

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

export function ProviderInstallationSection(props: InstallationSectionProps) {
  const { t } = useTranslation();
  const read = useInstallation(props);
  const { inspection, checks, operation, refresh, update, cancel } = read;
  const refreshMutation = refresh.mutate;
  const updateMutation = update.mutate;
  const cancelMutation = cancel.mutate;
  const refreshClick = useCallback(() => refreshMutation(), [refreshMutation]);
  const updateClick = useCallback(() => updateMutation(), [updateMutation]);
  const cancelClick = useCallback(() => cancelMutation(), [cancelMutation]);
  if (!props.enabled) return null;
  const installed = inspection.data;
  const current = operation.data;
  const running = current?.status === "running";
  const busy = running || update.isPending;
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
            {installed.canUpdate ? (
              <Button
                variant="outline"
                size="sm"
                disabled={busy}
                onClick={updateClick}
                data-testid="provider-installation-update"
              >
                {running
                  ? t("settings.providers.installation.updating")
                  : t("settings.providers.installation.update")}
              </Button>
            ) : null}
          </SettingsRow>
        ) : null}
        {installed ? <InstallationLink installed={installed} /> : null}
        {errors ? <FieldError className="px-4 pb-3 text-xs">{errors}</FieldError> : null}
        {current ? (
          <UpdateOperation
            current={current}
            provider={props.provider}
            cancelling={cancel.isPending}
            cancel={cancelClick}
          />
        ) : null}
      </SettingsCard>
    </SettingsSection>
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
  provider: string;
  cancelling: boolean;
  cancel: () => void;
}
function UpdateOperation({ current, provider, cancelling, cancel }: UpdateOperationProps) {
  const { t } = useTranslation();
  const hint =
    provider === "opencode"
      ? t("settings.providers.installation.restartOpenCode")
      : t("settings.providers.installation.newAgents");
  return (
    <div className="space-y-2 px-4 pb-3" data-testid="provider-installation-operation">
      <div className="flex items-center justify-between gap-2">
        <span className="text-xs" role="status">
          {t(`settings.providers.installation.operation.${current.status}`)}
        </span>
        {current.status === "running" ? (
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
