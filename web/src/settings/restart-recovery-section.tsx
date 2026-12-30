import { useState, useMemo, useCallback } from "react";
import { useTranslation } from "react-i18next";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { toErrorMessage } from "@/lib/error-messages";
import { useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { Button } from "@/ui/button";
import { Item, ItemContent, ItemTitle, ItemDescription } from "@/ui/item";
import { Switch } from "@/ui/switch";
import { AdaptiveModalSheet } from "@/widgets/adaptive-modal-sheet";
import { SettingsTextArea } from "@/widgets/settings-textarea";

export function RestartRecoverySection({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const connected = useHostRuntimeIsConnected(serverId);
  const { config, patchConfig, isFetching, readError } = useDaemonConfig(serverId);
  const [initial, setInitial] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const disabled = !connected || saving || !config || isFetching || !!readError;
  const close = useCallback(() => {
    if (!saving) {
      setInitial(null);
      setError(null);
    }
  }, [saving]);
  const save = useCallback(
    async (patch: { resumeOnStartup: boolean } | { resumePrompt: string }) => {
      if (disabled) return;
      setSaving(true);
      setError(null);
      try {
        await patchConfig(patch);
        setInitial(null);
      } catch (err) {
        setError(toErrorMessage(err));
      } finally {
        setSaving(false);
      }
    },
    [disabled, patchConfig],
  );
  const open = useCallback(() => {
    if (config) {
      setError(null);
      setInitial(config.resumePrompt);
    }
  }, [config]);
  const toggle = useCallback((resumeOnStartup: boolean) => void save({ resumeOnStartup }), [save]);
  const savePrompt = useCallback((resumePrompt: string) => void save({ resumePrompt }), [save]);
  if (!config && initial === null) return null;
  const title = t("settings.host.tools.restartRecovery.title");

  return (
    <SettingsSection title={t("settings.host.tools.restartRecovery.section")}>
      <Item variant="outline" data-testid="host-page-restart-recovery-card">
        <ItemContent>
          <ItemTitle>{title}</ItemTitle>
          <ItemDescription className="line-clamp-none">
            {t("settings.host.tools.restartRecovery.description")}
          </ItemDescription>
        </ItemContent>
        <Button
          size="sm"
          variant="outline"
          data-testid="host-page-restart-recovery-edit"
          disabled={disabled || !config?.resumeOnStartup}
          onClick={open}
        >
          {t("settings.host.tools.restartRecovery.edit")}
        </Button>
        <Switch
          aria-label={title}
          checked={config?.resumeOnStartup ?? false}
          disabled={disabled}
          data-testid="host-page-restart-recovery-switch"
          onCheckedChange={toggle}
        />
      </Item>
      {initial === null && error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
      {initial !== null && (
        <PromptEditor
          initial={initial}
          connected={connected}
          changed={!!config && (!config.resumeOnStartup || config.resumePrompt !== initial)}
          disabled={disabled}
          saving={saving}
          error={error ?? readError?.message}
          close={close}
          save={savePrompt}
        />
      )}
    </SettingsSection>
  );
}

function PromptEditor({
  initial,
  connected,
  changed,
  disabled,
  saving,
  error,
  close,
  save,
}: {
  initial: string;
  connected: boolean;
  changed: boolean;
  disabled: boolean;
  saving: boolean;
  error?: string;
  close: () => void;
  save: (prompt: string) => void;
}) {
  const { t } = useTranslation();
  const [draft, setDraft] = useState(initial);
  const prompt = t("settings.host.tools.restartRecovery.prompt");
  const header = useMemo(() => ({ title: prompt }), [prompt]);
  const changeDraft = useCallback(
    (value: string) => {
      if (!saving) setDraft(value);
    },
    [saving],
  );
  const submit = useCallback(() => save(draft), [draft, save]);
  return (
    <AdaptiveModalSheet
      header={header}
      visible
      onClose={close}
      desktopMaxWidth={560}
      testID="host-page-restart-recovery-sheet"
    >
      <SettingsTextArea
        accessibilityLabel={prompt}
        testID="host-page-restart-recovery-prompt-input"
        value={draft}
        onChangeText={changeDraft}
      />
      {!connected && (
        <p role="status" data-testid="host-page-restart-recovery-offline">
          {t("workspace.terminal.hostDisconnected")}
        </p>
      )}
      {connected && changed && (
        <p role="alert">{t("settings.host.tools.restartRecovery.changed")}</p>
      )}
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
      <div className="flex justify-end gap-2">
        <Button size="sm" variant="ghost" disabled={saving} onClick={close}>
          {t("common.actions.cancel")}
        </Button>
        <Button
          size="sm"
          disabled={disabled || !!changed || !draft.trim() || initial === draft}
          onClick={submit}
          data-testid="host-page-restart-recovery-save"
        >
          {t("common.actions.save")}
        </Button>
      </div>
    </AdaptiveModalSheet>
  );
}
