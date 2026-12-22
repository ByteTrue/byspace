import { NotificationOperationError } from "@/push-notifications/errors";
import type { PushConnection } from "@/push-notifications/internal/types";
import { useCallback, useEffect, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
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
  subscribeWebPushState,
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
        {hosts.map((host) => (
          <WebPushHostRow key={host.serverId} serverId={host.serverId} label={host.label} />
        ))}
      </ItemGroup>
    </SettingsSection>
  );
}
function WebPushHostRow(props: { serverId: string; label: string }) {
  const connection = useHostRuntimeConnection(props.serverId);
  const isConnected = useHostRuntimeIsConnected(props.serverId);
  return (
    <WebPushHostControls
      serverId={props.serverId}
      label={props.label}
      connection={connection}
      isConnected={isConnected}
    />
  );
}

export function WebPushHostControls(props: {
  serverId: string;
  label: string;
  connection: PushConnection | null;
  isConnected: boolean;
}) {
  const { t } = useTranslation();
  const { connection, isConnected } = props;
  const [state, setState] = useState<WebPushState>("unavailable");
  const queryClient = useQueryClient();
  const action = useMutation({
    mutationFn: async (operation: "enable" | "disable") => {
      if (operation === "disable") {
        await revokePushNotifications({ connection, serverId: props.serverId });
        return getWebPushState(connection, props.serverId);
      }
      if (!connection) throw new NotificationOperationError("push-connection");
      return enableWebPush({ connection, serverId: props.serverId, queryClient });
    },
    onSuccess: setState,
    onError: () => setState("error"),
  });
  const isBusy = action.isPending;
  const { mutate } = action;
  const handleEnable = useCallback(() => mutate("enable"), [mutate]);
  const handleDisable = useCallback(() => mutate("disable"), [mutate]);

  useEffect(() => {
    let cancelled = false;
    const sync = async () => {
      const next = await getWebPushState(connection, props.serverId);
      if (!cancelled) {
        setState(next);
      }
    };
    void sync().catch(() => setState("error"));
    const unsubscribe = subscribeWebPushState(props.serverId, () => {
      void sync().catch(() => setState("error"));
    });
    window.addEventListener("focus", sync);
    return () => {
      cancelled = true;
      unsubscribe();
      window.removeEventListener("focus", sync);
    };
  }, [connection, props.serverId, isConnected]);

  const displayState = action.isError ? "error" : state;
  const hint = stateHint(displayState, t);

  return (
    <Item variant="outline">
      <ItemContent>
        <ItemTitle>{props.label}</ItemTitle>
        <ItemDescription>{hint}</ItemDescription>
      </ItemContent>
      {displayState === "prompt" || displayState === "error" ? (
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
      {displayState === "enabled" || displayState === "error" ? (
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
    case "error":
      return t("settings.notifications.webPush.state.error");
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
