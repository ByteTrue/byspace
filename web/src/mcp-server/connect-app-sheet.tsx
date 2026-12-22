import { useCallback, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import type { McpServerStatus } from "@/protocol/messages";
import { SettingsCard, SettingsDetailRow } from "@/components/settings";
import { Alert, AlertDescription } from "@/ui/alert";
import { Button } from "@/ui/button";
import { openExternalUrl } from "@/platform/open-external-url";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import {
  CONNECT_APPS,
  connectGuide,
  snippetText,
  type ConnectApp,
  type ConnectAppId,
  type ConnectGuideMode,
} from "./connect-apps";
import { ConnectAppIcon } from "./connect-app-icon";
import { TokenCreator } from "./grant-sheets";
import type { McpServerModel } from "./model";
import { CopyBlock, Steps } from "./parts";

function useAppName(): (app: ConnectApp) => string {
  const { t } = useTranslation();
  return useCallback((app: ConnectApp) => app.name ?? t("mcpServer.connect.other"), [t]);
}

export function ConnectAppSheet({
  model,
  status,
  signInSupported,
  visible,
  onClose,
}: {
  model: McpServerModel;
  status: McpServerStatus;
  signInSupported: boolean;
  visible: boolean;
  onClose(): void;
}) {
  const { t } = useTranslation();
  const appName = useAppName();
  const [chosen, setChosen] = useState<ConnectAppId | null>(null);
  const app = CONNECT_APPS.find((entry) => entry.id === chosen) ?? null;
  const back = useCallback(() => setChosen(null), []);
  const close = useCallback(() => {
    setChosen(null);
    onClose();
  }, [onClose]);
  const load =
    visible && app ? (
      <ConnectAppSteps
        key={app.id}
        model={model}
        status={status}
        signInSupported={signInSupported}
        app={app}
      />
    ) : (
      <SettingsCard>
        {CONNECT_APPS.map((entry) => (
          <AppRow key={entry.id} app={entry} name={appName(entry)} onChoose={setChosen} />
        ))}
      </SettingsCard>
    );
  const header = useMemo<SheetHeader>(() => {
    if (!app) return { title: t("mcpServer.connect.title") };
    const leading = <ConnectAppIcon id={app.id} />;
    return {
      title: appName(app),
      leading,
      back: { onPress: back, label: t("common.actions.back") },
    };
  }, [app, appName, back, t]);
  return (
    <AdaptiveModalSheet
      header={header}
      visible={visible}
      onClose={close}
      desktopMaxWidth={520}
      testID="mcp-server-connect"
    >
      {load}
    </AdaptiveModalSheet>
  );
}

function AppRow({
  app,
  name,
  onChoose,
}: {
  app: ConnectApp;
  name: string;
  onChoose(id: ConnectAppId): void;
}) {
  const choose = useCallback(() => onChoose(app.id), [app.id, onChoose]);
  const leading = useMemo(() => <ConnectAppIcon id={app.id} />, [app.id]);
  return (
    <SettingsDetailRow
      label={name}
      leading={leading}
      onPress={choose}
      testID={`mcp-server-connect-${app.id}`}
    />
  );
}

export function ConnectAppSteps({
  model,
  status,
  signInSupported,
  app,
}: {
  model: McpServerModel;
  status: McpServerStatus;
  signInSupported: boolean;
  app: ConnectApp;
}) {
  const { t } = useTranslation();
  const appName = useAppName();
  const name = appName(app);
  const guide = connectGuide(status, app, signInSupported);
  if (guide.kind === "ready") {
    return <ReadySteps model={model} app={app} name={name} url={guide.url} mode={guide.mode} />;
  }
  let notice: string;
  switch (guide.kind) {
    case "no-url":
      notice = t("mcpServer.urls.none");
      break;
    case "needs-public":
      notice = t("mcpServer.connect.needsPublic", { app: name });
      break;
    case "needs-sign-in":
      notice = t("mcpServer.connect.needsSignIn", { app: name });
      break;
    case "needs-host-update":
      notice = t("mcpServer.connect.needsHostUpdate", { app: name });
      break;
  }
  return (
    <Alert data-testid={`mcp-server-connect-${guide.kind}`}>
      <AlertDescription>{notice}</AlertDescription>
    </Alert>
  );
}

const STEPS_KEY = {
  token: "tokenSteps",
  signIn: "signInSteps",
  none: "noAuthSteps",
} as const satisfies Record<ConnectGuideMode, string>;

function ReadySteps({
  model,
  app,
  name,
  url,
  mode,
}: {
  model: McpServerModel;
  app: ConnectApp;
  name: string;
  url: string;
  mode: ConnectGuideMode;
}) {
  const { t } = useTranslation();
  const [token, setToken] = useState<string | null>(null);
  const snippet = snippetText(app, { url, mode, token });
  const openLink = app.open ? app.open(url) : null;
  const open = useCallback(() => {
    if (openLink) void openExternalUrl(openLink);
  }, [openLink]);
  const stepsText = t(`mcpServer.connect.${STEPS_KEY[mode]}.${app.id}`);
  const snippetLabel = t(
    app.snippet?.kind === "message" ? "mcpServer.connect.message" : "mcpServer.connect.config",
  );
  const openButton = useMemo(
    () =>
      openLink ? (
        <Button
          type="button"
          variant="default"
          onClick={open}
          data-testid="mcp-server-connect-open"
        >
          {t("mcpServer.connect.open", { app: name })}
        </Button>
      ) : null,
    [name, open, openLink, t],
  );
  return (
    <div className="flex flex-col gap-4">
      {mode === "none" ? (
        <Alert data-testid="mcp-server-connect-no-auth">
          <AlertDescription>{t("mcpServer.connect.noAuthNotice")}</AlertDescription>
        </Alert>
      ) : null}
      <Steps text={stepsText} />
      {mode === "token" ? (
        <TokenCreator model={model} defaultName={name} onCreated={setToken} />
      ) : null}
      <CopyBlock label={t("mcpServer.connect.url")} value={url} testID="mcp-server-connect-url" />
      {snippet && app.snippet ? (
        <CopyBlock label={snippetLabel} value={snippet} testID="mcp-server-connect-snippet" />
      ) : null}
      {openButton}
      {app.docsUrl ? (
        <a
          href={app.docsUrl}
          target="_blank"
          rel="noreferrer"
          className="self-start text-sm underline"
          data-testid="mcp-server-connect-docs"
        >
          {t("mcpServer.connect.docs", { app: name })}
        </a>
      ) : null}
    </div>
  );
}
