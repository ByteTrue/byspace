import { useCallback, useMemo, useState } from "react";
import { CircleAlert, TriangleAlert } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { McpServerStatus } from "@/protocol/messages";
import { SettingsCard, SettingsRow, SettingsSection } from "@/components/settings";
import { Alert, AlertTitle, AlertAction, AlertDescription } from "@/ui/alert";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";
import { AccessSection } from "./access-section";
import { ConnectAppSheet } from "./connect-app-sheet";
import { mcpServerModelFor, useMcpServer } from "./host";
import type { McpServerModel } from "./model";
import { ActionRow } from "./parts";
import { ServerSection, UrlsSection } from "./server-section";

export function McpServerSettings({
  serverId,
  model,
}: {
  serverId: string;
  model?: McpServerModel;
}) {
  const { t } = useTranslation();
  const resolvedModel = model ?? mcpServerModelFor(serverId);
  const state = useMcpServer(resolvedModel);
  if (state.host === "offline") {
    if (state.retained) {
      return (
        <div>
          <Alert data-testid="mcp-server-offline">
            <TriangleAlert />
            <AlertTitle>{t("common.connectionStatus.offline")}</AlertTitle>
            <AlertDescription>{t("mcpServer.unavailable")}</AlertDescription>
          </Alert>
          <SettingsSection title={t("mcpServer.server.section")}>
            <SettingsCard>
              <SettingsRow
                label={t("mcpServer.server.enable")}
                right={t(
                  state.retained.enabled
                    ? "agentControls.features.on"
                    : "agentControls.features.off",
                )}
              />
            </SettingsCard>
          </SettingsSection>
          <SettingsCard>
            <SettingsRow label={t("mcpServer.urls.section")} disabled />
            <SettingsRow label={t("mcpServer.auth.section")} disabled />
            <SettingsRow label={t("mcpServer.guides.section")} disabled />
          </SettingsCard>
        </div>
      );
    }
    return (
      <SettingsCard>
        <SettingsRow label="" hint={t("mcpServer.unavailable")} testID="mcp-server-unavailable" />
      </SettingsCard>
    );
  }
  if (state.status.kind === "error") {
    return (
      <LoadError
        title={t("mcpServer.title")}
        message={t("mcpServer.loadFailed", { message: state.status.message })}
        retry={resolvedModel.retry}
      />
    );
  }
  if (state.status.kind === "loading") {
    return (
      <div className="flex justify-center py-8" data-testid="mcp-server-loading">
        <Spinner className="size-6 text-muted-foreground" />
      </div>
    );
  }
  const status = state.status.value;
  return (
    <div key={JSON.stringify([serverId, state.revision])}>
      <ServerSection model={resolvedModel} status={status} readOnly={!state.mayConfigure} />
      {state.mayConfigure ? (
        <UrlsSection serverId={serverId} model={resolvedModel} status={status} />
      ) : null}
      {state.access.kind === "error" ? (
        <LoadError
          title={t("mcpServer.presets.label")}
          message={t("mcpServer.access.loadFailed", { message: state.access.message })}
          retry={resolvedModel.retry}
        />
      ) : (
        <AccessSection model={resolvedModel} status={status} access={state.access} />
      )}
      {state.access.kind === "ready" ? (
        <SetupGuidesSection model={resolvedModel} status={status} />
      ) : null}
    </div>
  );
}

function LoadError({
  title,
  message,
  retry,
}: {
  title: string;
  message: string;
  retry: () => void;
}) {
  const { t } = useTranslation();
  return (
    <Alert variant="destructive">
      <CircleAlert />
      <AlertTitle>{title}</AlertTitle>
      <AlertDescription className="wrap-anywhere">{message}</AlertDescription>
      <AlertAction>
        <Button
          type="button"
          size="sm"
          variant="outline"
          onClick={retry}
          data-testid="mcp-server-retry"
        >
          {t("common.actions.retry")}
        </Button>
      </AlertAction>
    </Alert>
  );
}

function SetupGuidesSection({ model, status }: { model: McpServerModel; status: McpServerStatus }) {
  const { t } = useTranslation();
  const [connecting, setConnecting] = useState(false);
  const openConnect = useCallback(() => setConnecting(true), []);
  const closeConnect = useCallback(() => setConnecting(false), []);
  const hasUrls = status.mcpUrls.length > 0;
  const guideBody = useMemo(
    () =>
      hasUrls ? (
        <ActionRow
          label={t("mcpServer.guides.connect")}
          hint={t("mcpServer.guides.connectHint")}
          actionLabel={t("mcpServer.guides.connect")}
          onPress={openConnect}
          testID="mcp-server-connect-app"
        />
      ) : (
        <SettingsRow label="" hint={t("mcpServer.guides.none")} />
      ),
    [hasUrls, openConnect, t],
  );
  return (
    <SettingsSection title={t("mcpServer.guides.section")}>
      <SettingsCard>{guideBody}</SettingsCard>
      <ConnectAppSheet model={model} status={status} visible={connecting} onClose={closeConnect} />
    </SettingsSection>
  );
}
