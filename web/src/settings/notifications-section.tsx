import { useCallback, useEffect, useMemo, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { useAppSettings } from "@/hooks/use-settings";
import { APP_SETTINGS_QUERY_KEY } from "@/hooks/use-settings/storage";
import type {
  NotificationEvent,
  NotificationPreferences,
} from "@/protocol/notification-preferences";
import { Alert, AlertTitle } from "@/ui/alert";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/ui/item";
import { Switch } from "@/ui/switch";
import { Button } from "@/ui/button";
import {
  getNotificationPermission,
  requestNotificationPermission,
} from "@/push-notifications/os-notifications";

const EVENTS: NotificationEvent[] = [
  "agentPermission",
  "agentError",
  "agentFinished",
  "terminalNeedsInput",
  "terminalFinished",
];

export function NotificationsSection() {
  const { t } = useTranslation();
  const { settings, updateSettings, isLoading, error } = useAppSettings();
  const queryClient = useQueryClient();
  const [permission, setPermission] = useState(getNotificationPermission);
  const authorization = useMutation({
    mutationFn: requestNotificationPermission,
    onSuccess: setPermission,
  });
  useEffect(() => {
    function refreshPermission() {
      setPermission(getNotificationPermission());
    }
    window.addEventListener("focus", refreshPermission);
    return () => window.removeEventListener("focus", refreshPermission);
  }, []);
  const mutation = useMutation({
    mutationFn: (notifications: NotificationPreferences) => updateSettings({ notifications }),
    onError: () => queryClient.invalidateQueries({ queryKey: APP_SETTINGS_QUERY_KEY }),
  });
  const preferences = settings.notifications;
  const disabled = isLoading || mutation.isPending;
  const { mutate: save } = mutation;
  const { mutate: authorize } = authorization;
  const handleAuthorize = useCallback(() => authorize(), [authorize]);
  const handleEnabled = useCallback(
    (enabled: boolean) => save({ ...preferences, enabled }),
    [preferences, save],
  );
  const handlePreviews = useCallback(
    (hidePreviews: boolean) => save({ ...preferences, hidePreviews }),
    [preferences, save],
  );
  const eventRows = useMemo(
    () =>
      EVENTS.map((event) => ({
        event,
        onCheckedChange: (enabled: boolean) =>
          save({ ...preferences, events: { ...preferences.events, [event]: enabled } }),
      })),
    [preferences, save],
  );

  return (
    <SettingsSection
      title={t("settings.notifications.title")}
      info={t("settings.notifications.description")}
    >
      {error || mutation.isError ? (
        <Alert variant="destructive">
          <AlertTitle>{t("settings.notifications.saveFailed")}</AlertTitle>
        </Alert>
      ) : null}
      {permission === "default" ? (
        <Button variant="outline" disabled={authorization.isPending} onClick={handleAuthorize}>
          {t("settings.notifications.allow")}
        </Button>
      ) : null}
      {permission === "denied" ? (
        <Alert>
          <AlertTitle>{t("settings.notifications.denied")}</AlertTitle>
        </Alert>
      ) : null}
      {permission === "unsupported" ? (
        <Alert>
          <AlertTitle>{t("settings.notifications.unsupported")}</AlertTitle>
        </Alert>
      ) : null}
      {authorization.isError ? (
        <Alert variant="destructive">
          <AlertTitle>{t("settings.notifications.authorizationFailed")}</AlertTitle>
        </Alert>
      ) : null}
      <ItemGroup>
        <Item variant="outline">
          <ItemContent>
            <ItemTitle>{t("settings.notifications.enabled")}</ItemTitle>
            <ItemDescription>{t("settings.notifications.enabledHint")}</ItemDescription>
          </ItemContent>
          <Switch
            aria-label={t("settings.notifications.enabled")}
            checked={preferences.enabled}
            disabled={disabled}
            onCheckedChange={handleEnabled}
          />
        </Item>
        <Item variant="outline">
          <ItemContent>
            <ItemTitle>{t("settings.notifications.hidePreviews")}</ItemTitle>
            <ItemDescription>{t("settings.notifications.hidePreviewsHint")}</ItemDescription>
          </ItemContent>
          <Switch
            aria-label={t("settings.notifications.hidePreviews")}
            checked={preferences.hidePreviews}
            disabled={disabled}
            onCheckedChange={handlePreviews}
          />
        </Item>
        {eventRows.map(({ event, onCheckedChange }) => (
          <Item variant="outline" key={event}>
            <ItemContent>
              <ItemTitle>{t(`settings.notifications.events.${event}`)}</ItemTitle>
            </ItemContent>
            <Switch
              aria-label={t(`settings.notifications.events.${event}`)}
              checked={preferences.events[event]}
              disabled={disabled}
              onCheckedChange={onCheckedChange}
            />
          </Item>
        ))}
      </ItemGroup>
    </SettingsSection>
  );
}
