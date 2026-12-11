// Port of archive/expo-app:packages/app/src/screens/settings/web-push-section.tsx: browser notifications, one
// row per host. Same logic, DOM view.
import { useCallback, useEffect, useState } from "react";
import { Info } from "lucide-react";
import { Alert, AlertTitle } from "@/ui/alert";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { Button } from "@/ui/button";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import {
  enableWebPush,
  getWebPushState,
  isWebPushSupported,
  revokePushNotifications,
  type WebPushState,
} from "@/push-notifications";
import {
  useHostRuntimeConnection,
  useHostRuntimeIsConnected,
  useHosts,
} from "@/runtime/host-runtime";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/ui/item";

/**
 * Browser notifications, one row per host: each daemon signs pushes with its own
 * VAPID key, so each is subscribed separately.
 */
export function WebPushSection() {
  const { t } = useTranslation();
  const hosts = useHosts();

  if (!isWebPushSupported()) {
    return (
      <SettingsSection title={t("settings.notifications.webPush.title")}>
        <Alert data-testid="web-push-unsupported">
          <Info />
          <AlertTitle>{t("settings.notifications.webPush.unsupported")}</AlertTitle>
        </Alert>
      </SettingsSection>
    );
  }

  return (
    <SettingsSection
      title={t("settings.notifications.webPush.title")}
      info={t("settings.notifications.webPush.description")}
    >
      {isIosBrowser() ? (
        <Alert data-testid="web-push-ios-hint">
          <Info />
          <AlertTitle>{t("settings.notifications.webPush.iosHomeScreenHint")}</AlertTitle>
        </Alert>
      ) : null}
      <ItemGroup>
        {hosts.map((host, index) => (
          <WebPushHostRow
            key={host.serverId}
            serverId={host.serverId}
            label={host.label}
            withBorder={index > 0}
          />
        ))}
      </ItemGroup>
    </SettingsSection>
  );
}

function WebPushHostRow(props: { serverId: string; label: string; withBorder: boolean }) {
  const { t } = useTranslation();
  const connection = useHostRuntimeConnection(props.serverId);
  const isConnected = useHostRuntimeIsConnected(props.serverId);
  const [state, setState] = useState<WebPushState>("unavailable");
  const [isBusy, setIsBusy] = useState(false);

  useEffect(() => {
    let cancelled = false;
    const sync = async () => {
      const next = await getWebPushState(connection, props.serverId);
      if (!cancelled) {
        setState(next);
      }
    };
    void sync();
    return () => {
      cancelled = true;
    };
  }, [connection, props.serverId, isConnected]);

  const handleEnable = useCallback(() => {
    if (!connection) {
      return;
    }
    setIsBusy(true);
    const enable = async () => {
      try {
        setState(await enableWebPush({ connection, serverId: props.serverId }));
      } catch {
        // Retryable: stay in "prompt" so the button remains.
        setState("prompt");
      } finally {
        setIsBusy(false);
      }
    };
    void enable();
  }, [connection, props.serverId]);

  const handleDisable = useCallback(() => {
    setIsBusy(true);
    const disable = async () => {
      try {
        await revokePushNotifications({ connection, serverId: props.serverId });
      } finally {
        setState(await getWebPushState(connection, props.serverId));
        setIsBusy(false);
      }
    };
    void disable();
  }, [connection, props.serverId]);

  const hint = stateHint(state, t);

  return (
    <Item variant="outline">
      <ItemContent>
        <ItemTitle>{props.label}</ItemTitle>
        <ItemDescription>{hint}</ItemDescription>
      </ItemContent>
      {state === "prompt" ? (
        <Button
          variant="outline"
          size="sm"
          onClick={handleEnable}
          data-testid={`web-push-enable-${props.serverId}`}
          disabled={!isConnected || isBusy}
        >
          {isBusy
            ? t("settings.notifications.webPush.enabling")
            : t("settings.notifications.webPush.enable")}
        </Button>
      ) : null}
      {state === "enabled" ? (
        <Button
          variant="outline"
          size="sm"
          onClick={handleDisable}
          data-testid={`web-push-disable-${props.serverId}`}
          disabled={isBusy}
        >
          {isBusy
            ? t("settings.notifications.webPush.disabling")
            : t("settings.notifications.webPush.disable")}
        </Button>
      ) : null}
    </Item>
  );
}

function stateHint(state: WebPushState, t: TFunction): string {
  switch (state) {
    case "enabled":
      return t("settings.notifications.webPush.state.enabled");
    case "prompt":
      return t("settings.notifications.webPush.state.prompt");
    case "denied":
      return t("settings.notifications.webPush.state.denied");
    case "unavailable":
      return t("settings.notifications.webPush.state.unavailable");
    case "unsupported":
      return t("settings.notifications.webPush.state.unsupported");
  }
}

function isIosBrowser(): boolean {
  if (typeof navigator === "undefined") {
    return false;
  }
  // iPadOS reports itself as Macintosh, so touch support separates it from a Mac.
  return (
    /iPad|iPhone|iPod/.test(navigator.userAgent) ||
    (navigator.userAgent.includes("Macintosh") && navigator.maxTouchPoints > 1)
  );
}
