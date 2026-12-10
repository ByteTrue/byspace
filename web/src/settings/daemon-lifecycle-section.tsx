import { CircleAlert } from "lucide-react";
import { useCallback, useRef, useState, type ReactElement } from "react";
import { useTranslation } from "react-i18next";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { toErrorMessage } from "@/lib/error-messages";
import type { KeepAwakeLevel, MutableDaemonConfigPatch } from "@/protocol/messages";
import { Alert, AlertDescription, AlertTitle } from "@/ui/alert";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/ui/item";
import { Switch } from "@/ui/switch";
import { Tabs, TabsList, TabsTrigger } from "@/ui/tabs";

const CHECK_INTERVAL_OPTIONS = [
  { minutes: 30, labelKey: "settings.host.daemon.lifecycle.checkInterval.every30Minutes" },
  { minutes: 60, labelKey: "settings.host.daemon.lifecycle.checkInterval.everyHour" },
  { minutes: 360, labelKey: "settings.host.daemon.lifecycle.checkInterval.every6Hours" },
  { minutes: 1440, labelKey: "settings.host.daemon.lifecycle.checkInterval.every24Hours" },
] as const;

const KEEP_AWAKE_OPTIONS = [
  { level: "off", labelKey: "settings.host.daemon.lifecycle.keepAwake.off" },
  { level: "system", labelKey: "settings.host.daemon.lifecycle.keepAwake.system" },
  { level: "display", labelKey: "settings.host.daemon.lifecycle.keepAwake.display" },
] as const satisfies ReadonlyArray<{ level: KeepAwakeLevel; labelKey: string }>;

/**
 * The daemon's own lifecycle settings — its update preferences, keep-awake and start-at-login — as
 * an ordinary settings section on the Host's daemon page. It renders what the daemon's
 * configuration channel reports and writes through the same channel: the defaults are the
 * daemon's, and nothing here keeps a settings store of its own.
 */
export function DaemonLifecycleSection({ serverId }: { serverId: string }): ReactElement | null {
  const { t } = useTranslation();
  const { config, patchConfig } = useDaemonConfig(serverId);
  const [isSaving, setIsSaving] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);
  // A control can act twice inside one gesture — a tab trigger acts on mousedown and again on the
  // focus that follows — and state has not re-rendered when the second event arrives, so the
  // guard is a ref.
  const savingRef = useRef(false);

  const update = config?.update;
  const keepAwake = config?.keepAwake;
  const startAtLogin = config?.startAtLogin;

  const apply = useCallback(
    (patch: MutableDaemonConfigPatch) => {
      if (savingRef.current) {
        return;
      }
      savingRef.current = true;
      setIsSaving(true);
      setSaveError(null);
      // No optimistic flip: a control keeps showing what the daemon last reported, so a rejected
      // patch leaves it on the persisted value.
      void patchConfig(patch)
        .catch((error: unknown) => {
          setSaveError(toErrorMessage(error));
        })
        .finally(() => {
          savingRef.current = false;
          setIsSaving(false);
        });
    },
    [patchConfig],
  );

  const handleAutoCheckChange = useCallback(
    (value: boolean) => apply({ update: { autoCheck: value } }),
    [apply],
  );
  const handleCheckIntervalChange = useCallback(
    (value: string) => apply({ update: { checkIntervalMinutes: Number.parseInt(value, 10) } }),
    [apply],
  );
  const handleAutoDownloadChange = useCallback(
    (value: boolean) => apply({ update: { autoDownload: value } }),
    [apply],
  );
  const handleIdleAutoRestartChange = useCallback(
    (value: boolean) => apply({ update: { idleAutoRestart: value } }),
    [apply],
  );
  const handleKeepAwakeChange = useCallback(
    (value: string) => apply({ keepAwake: value as KeepAwakeLevel }),
    [apply],
  );
  const handleStartAtLoginChange = useCallback(
    (value: boolean) => apply({ startAtLogin: value }),
    [apply],
  );

  // Nothing before the daemon has answered, and nothing for settings it does not report.
  if (!config || (!update && keepAwake === undefined && startAtLogin === undefined)) {
    return null;
  }

  return (
    <SettingsSection
      title={t("settings.host.daemon.lifecycle.sectionTitle")}
      testID="daemon-lifecycle-section"
    >
      <ItemGroup data-testid="daemon-lifecycle-card">
        {update ? (
          <>
            <Item variant="outline">
              <ItemContent>
                <ItemTitle>{t("settings.host.daemon.lifecycle.autoCheck.title")}</ItemTitle>
                <ItemDescription>
                  {t("settings.host.daemon.lifecycle.autoCheck.hint")}
                </ItemDescription>
              </ItemContent>
              <Switch
                checked={update.autoCheck}
                disabled={isSaving}
                onCheckedChange={handleAutoCheckChange}
                aria-label={t("settings.host.daemon.lifecycle.autoCheck.title")}
                data-testid="daemon-lifecycle-auto-check"
              />
            </Item>
            <Item variant="outline">
              <ItemContent>
                <ItemTitle>{t("settings.host.daemon.lifecycle.checkInterval.title")}</ItemTitle>
                <ItemDescription>
                  {t("settings.host.daemon.lifecycle.checkInterval.hint")}
                </ItemDescription>
              </ItemContent>
              <Tabs
                value={String(update.checkIntervalMinutes)}
                onValueChange={handleCheckIntervalChange}
              >
                <TabsList>
                  {CHECK_INTERVAL_OPTIONS.map((option) => (
                    <TabsTrigger
                      key={option.minutes}
                      value={String(option.minutes)}
                      disabled={isSaving}
                      data-testid={`daemon-lifecycle-check-interval-${option.minutes}`}
                    >
                      {t(option.labelKey)}
                    </TabsTrigger>
                  ))}
                </TabsList>
              </Tabs>
            </Item>
            <Item variant="outline">
              <ItemContent>
                <ItemTitle>{t("settings.host.daemon.lifecycle.autoDownload.title")}</ItemTitle>
                <ItemDescription>
                  {t("settings.host.daemon.lifecycle.autoDownload.hint")}
                </ItemDescription>
              </ItemContent>
              <Switch
                checked={update.autoDownload}
                disabled={isSaving}
                onCheckedChange={handleAutoDownloadChange}
                aria-label={t("settings.host.daemon.lifecycle.autoDownload.title")}
                data-testid="daemon-lifecycle-auto-download"
              />
            </Item>
            <Item variant="outline">
              <ItemContent>
                <ItemTitle>{t("settings.host.daemon.lifecycle.idleAutoRestart.title")}</ItemTitle>
                <ItemDescription>
                  {t("settings.host.daemon.lifecycle.idleAutoRestart.hint")}
                </ItemDescription>
              </ItemContent>
              <Switch
                checked={update.idleAutoRestart}
                disabled={isSaving}
                onCheckedChange={handleIdleAutoRestartChange}
                aria-label={t("settings.host.daemon.lifecycle.idleAutoRestart.title")}
                data-testid="daemon-lifecycle-idle-auto-restart"
              />
            </Item>
          </>
        ) : null}
        {keepAwake !== undefined ? (
          <Item variant="outline">
            <ItemContent>
              <ItemTitle>{t("settings.host.daemon.lifecycle.keepAwake.title")}</ItemTitle>
              <ItemDescription>
                {t("settings.host.daemon.lifecycle.keepAwake.hint")}
              </ItemDescription>
            </ItemContent>
            <Tabs value={keepAwake} onValueChange={handleKeepAwakeChange}>
              <TabsList>
                {KEEP_AWAKE_OPTIONS.map((option) => (
                  <TabsTrigger
                    key={option.level}
                    value={option.level}
                    disabled={isSaving}
                    data-testid={`daemon-lifecycle-keep-awake-${option.level}`}
                  >
                    {t(option.labelKey)}
                  </TabsTrigger>
                ))}
              </TabsList>
            </Tabs>
          </Item>
        ) : null}
        {startAtLogin !== undefined ? (
          <Item variant="outline">
            <ItemContent>
              <ItemTitle>{t("settings.host.daemon.lifecycle.startAtLogin.title")}</ItemTitle>
              <ItemDescription>
                {t("settings.host.daemon.lifecycle.startAtLogin.hint")}
              </ItemDescription>
            </ItemContent>
            <Switch
              checked={startAtLogin}
              disabled={isSaving}
              onCheckedChange={handleStartAtLoginChange}
              aria-label={t("settings.host.daemon.lifecycle.startAtLogin.title")}
              data-testid="daemon-lifecycle-start-at-login"
            />
          </Item>
        ) : null}
      </ItemGroup>

      {saveError ? (
        <Alert variant="destructive" data-testid="daemon-lifecycle-save-error">
          <CircleAlert />
          <AlertTitle>{t("settings.host.daemon.lifecycle.saveErrorTitle")}</AlertTitle>
          <AlertDescription>{saveError}</AlertDescription>
        </Alert>
      ) : null}
    </SettingsSection>
  );
}
