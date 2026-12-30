import { CircleAlert, RotateCw } from "lucide-react";
import { useCallback, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { DaemonRpcError } from "@/rpc/error";
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/ui/alert";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";

const recoveryHints = {
  daemon_config_missing: "settings.host.configRead.missing",
  daemon_config_empty: "settings.host.configRead.empty",
  daemon_config_unreadable: "settings.host.configRead.unreadable",
  daemon_config_malformed: "settings.host.configRead.malformed",
  daemon_config_auth: "settings.host.configRead.auth",
  daemon_config_version: "settings.host.configRead.version",
} as const;

function recoveryHint(error: Error) {
  const code = error instanceof DaemonRpcError ? error.code : undefined;
  if (code && Object.hasOwn(recoveryHints, code)) {
    return recoveryHints[code as keyof typeof recoveryHints];
  }
  return "settings.host.configRead.loadErrorHint";
}

// One read and recovery state per group. Keep mounted forms and their drafts on a failed refresh.
export function DaemonConfigGate({
  serverId,
  children,
  renderChildrenWhileLoading = false,
}: {
  serverId: string;
  children: ReactNode;
  renderChildrenWhileLoading?: boolean;
}) {
  const { t } = useTranslation();
  const { config, readError, isLoading, isFetching, refetchConfig } = useDaemonConfig(serverId);
  const handleRetryConfig = useCallback(() => {
    void refetchConfig();
  }, [refetchConfig]);

  const loadError = readError ? (
    <Alert variant="destructive" data-testid="daemon-config-load-error">
      <CircleAlert />
      <AlertTitle>{t("settings.host.configRead.loadErrorTitle")}</AlertTitle>
      <AlertDescription>{t(recoveryHint(readError))}</AlertDescription>
      <AlertAction>
        <Button
          variant="outline"
          size="sm"
          disabled={isFetching}
          onClick={handleRetryConfig}
          data-testid="daemon-config-retry"
        >
          {isFetching ? (
            <Spinner data-icon="inline-start" />
          ) : (
            <RotateCw data-icon="inline-start" />
          )}
          {t(isFetching ? "settings.host.configRead.retrying" : "settings.host.configRead.retry")}
        </Button>
      </AlertAction>
    </Alert>
  ) : null;

  if (!config && isLoading && !renderChildrenWhileLoading) {
    return (
      <div
        role="status"
        data-testid="daemon-config-loading"
        className="flex min-h-24 items-center justify-center gap-2 text-sm text-muted-foreground"
      >
        <Spinner />
        {t("settings.host.configRead.loading")}
      </div>
    );
  }
  return (
    <>
      {loadError}
      {config || renderChildrenWhileLoading ? children : null}
    </>
  );
}
