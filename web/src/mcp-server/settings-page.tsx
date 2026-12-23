import { useCallback, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import type { McpServerStatus } from "@/protocol/messages";
import { SettingsCard, SettingsRow, SettingsSection } from "@/components/settings";
import { Alert, AlertDescription } from "@/ui/alert";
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
  if (state.host === "offline" || state.host === "unsupported") {
    return (
      <SettingsCard>
        <SettingsRow
          label=""
          hint={t(state.host === "offline" ? "mcpServer.unavailable" : "mcpServer.unsupported")}
          testID="mcp-server-unavailable"
        />
      </SettingsCard>
    );
  }
  if (state.status.kind === "error") {
    return (
      <Alert variant="destructive">
        <AlertDescription>
          {t("mcpServer.loadFailed", { message: state.status.message })}
        </AlertDescription>
      </Alert>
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
    <div>
      <ServerSection model={resolvedModel} status={status} />
      <UrlsSection serverId={serverId} model={resolvedModel} status={status} />
      <AccessSection
        model={resolvedModel}
        status={status}
        signInSupported={state.signIn}
        access={state.access}
      />
      <SetupGuidesSection model={resolvedModel} status={status} signInSupported={state.signIn} />
    </div>
  );
}

function SetupGuidesSection({
  model,
  status,
  signInSupported,
}: {
  model: McpServerModel;
  status: McpServerStatus;
  signInSupported: boolean;
}) {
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
      <ConnectAppSheet
        model={model}
        status={status}
        signInSupported={signInSupported}
        visible={connecting}
        onClose={closeConnect}
      />
    </SettingsSection>
  );
}
