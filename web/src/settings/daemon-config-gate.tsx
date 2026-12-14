import { CircleAlert, RotateCw } from "lucide-react";
import { useCallback, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/ui/alert";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";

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
      <AlertDescription>{t("settings.host.configRead.loadErrorHint")}</AlertDescription>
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
