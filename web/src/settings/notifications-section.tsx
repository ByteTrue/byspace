import { useCallback, useEffect, useMemo, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { SettingsCard, SettingsSwitch, SettingsSection } from "@/components/settings";
import { Info, TriangleAlert } from "lucide-react";
import { Spinner } from "@/ui/spinner";
import { notificationOperation } from "@/push-notifications/errors";
import { useAppSettings } from "@/hooks/use-settings";
import { APP_SETTINGS_QUERY_KEY } from "@/hooks/use-settings/storage";
import type {
  NotificationEvent,
  NotificationPreferences,
} from "@/protocol/notification-preferences";
import { Alert, AlertTitle } from "@/ui/alert";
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
    mutationFn: (notifications: NotificationPreferences) =>
      notificationOperation("settings-save", () => updateSettings({ notifications })),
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

  let status: string | null = null;
  let statusVariant: "default" | "destructive" = "default";
  if (error || mutation.isError) {
    status = t("settings.notifications.saveFailed");
    statusVariant = "destructive";
  } else if (authorization.isError) {
    status = t("settings.notifications.authorizationFailed");
    statusVariant = "destructive";
  } else if (permission === "denied") {
    status = t("settings.notifications.denied");
  } else if (permission === "unsupported") {
    status = t("settings.notifications.unsupported");
  }
  const StatusIcon = statusVariant === "destructive" ? TriangleAlert : Info;

  return (
    <SettingsSection
      title={t("settings.notifications.title")}
      info={t("settings.notifications.description")}
    >
      {status !== null ? (
        <Alert variant={statusVariant}>
          <StatusIcon />
          <AlertTitle>{status}</AlertTitle>
        </Alert>
      ) : null}
      {permission === "default" ? (
        <Button variant="outline" disabled={authorization.isPending} onClick={handleAuthorize}>
          {authorization.isPending ? <Spinner data-icon="inline-start" /> : null}
          {t("settings.notifications.allow")}
        </Button>
      ) : null}
      <SettingsCard>
        <SettingsSwitch
          label={t("settings.notifications.enabled")}
          hint={t("settings.notifications.enabledHint")}
          value={preferences.enabled}
          disabled={disabled}
          onValueChange={handleEnabled}
        />
        <SettingsSwitch
          label={t("settings.notifications.hidePreviews")}
          hint={t("settings.notifications.hidePreviewsHint")}
          value={preferences.hidePreviews}
          disabled={disabled}
          onValueChange={handlePreviews}
        />
        {eventRows.map(({ event, onCheckedChange }) => (
          <SettingsSwitch
            key={event}
            label={t(`settings.notifications.events.${event}`)}
            value={preferences.events[event]}
            disabled={disabled}
            onValueChange={onCheckedChange}
          />
        ))}
      </SettingsCard>
    </SettingsSection>
  );
}
