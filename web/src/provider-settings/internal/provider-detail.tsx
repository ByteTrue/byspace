import { useCallback, useMemo, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
  SettingsCard,
  SettingsDetailRow,
  SettingsRow,
  SettingsSection,
} from "@/components/settings";
import { Button } from "@/ui/button";
import { Switch } from "@/ui/switch";
import { Spinner } from "@/ui/spinner";
import type { TerminalAgentHookProviderId } from "@/protocol/messages";
import { ProviderTerminalIntegration } from "@/app/provider-terminal-integration";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { TERMINAL_AGENT_HOOK_PROVIDERS } from "@/settings/terminal-agent-hooks-config";
import { getAcpProviderCatalog } from "@/settings/use-acp-provider-catalog";
import { useProviderAccess } from "./use-provider-access";
import { useToast } from "@/contexts/toast-context";
import { useProvidersSnapshot } from "@/hooks/use-providers-snapshot";
import { resolveProviderDefinition, resolveProviderLabel } from "@/utils/provider-definitions";
import { readDetailSections } from "./detail-sections";
import { DiagnosticSheet } from "./diagnostic-sheet";
import { useProviderConfigActions, type ProviderEntry } from "./provider-config";
import { ProviderControls, ProviderCredentialControl } from "./provider-controls";
import { ProviderModels } from "./provider-models";
import { CodexEditor, useCodexSetup } from "./codex-setup";
import { CodexVariables } from "./codex-variables";
import { ProviderInstallationSection } from "../installation/section";
import { ProviderAccountUsage } from "../account-usage";
import { ProviderNotice } from "./provider-notice";
import { ProviderRefreshButton, useCheckedLabel, type ProviderRefresh } from "./provider-refresh";

function useDetailSnapshot(serverId: string) {
  const { connected, readable, denied } = useProviderAccess(serverId);
  const snapshot = useProvidersSnapshot(readable ? serverId : null);
  let problem: string | null = null;
  if (!connected) problem = "workspace.terminal.hostDisconnected";
  else if (denied || snapshot.error) problem = "settings.providers.unableToLoad";
  return { ...snapshot, entries: problem ? undefined : snapshot.entries, problem };
}

/** Everything on a provider's detail view. Used by the Settings page and the picker sheet. */
export function useProviderDetail({
  serverId,
  providerId,
  onRemoved,
}: {
  serverId: string;
  providerId: string;
  onRemoved: () => void;
}) {
  const { t } = useTranslation();
  const toast = useToast();
  const { entries, isLoading, isRefreshing, refresh, problem } = useDetailSnapshot(serverId);
  const actions = useProviderConfigActions(serverId);
  const { config } = useDaemonConfig(serverId);

  const entry = useMemo(() => {
    if (problem) return null;
    const live = entries?.find((item) => item.provider === providerId);
    if (live) return live;
    return actions.removing?.provider === providerId ? actions.removing : null;
  }, [actions.removing, entries, providerId, problem]);
  const targetProviderId = entry ? entry.provider : providerId;

  const label = resolveProviderLabel(targetProviderId, entries);
  const subtitle =
    resolveProviderDefinition(targetProviderId, entries)?.description || entry?.description || "";

  const [refreshingThis, setRefreshingThis] = useState(false);
  const runRefresh = useCallback(() => {
    setRefreshingThis(true);
    void refresh([providerId])
      .catch(() => toast.error(t("settings.providers.unableToLoad")))
      .finally(() => setRefreshingThis(false));
  }, [providerId, refresh, t, toast]);
  const refreshBusy = refreshingThis || isRefreshing || entry?.status === "loading";
  const providerRefresh = useMemo<ProviderRefresh>(
    () => ({ checkedAt: entry?.fetchedAt, busy: refreshBusy, run: runRefresh }),
    [entry?.fetchedAt, refreshBusy, runRefresh],
  );
  const handleRemoveEntry = useCallback(async () => {
    if (!entry) return;
    if (await actions.remove(entry, label)) {
      onRemoved();
    }
  }, [actions, entry, label, onRemoved]);

  let body: ReactNode;
  if (entry) {
    const customModelCount = config?.providers?.[entry.provider]?.additionalModels?.length ?? 0;
    body = (
      <ProviderDetailContent
        serverId={serverId}
        entry={entry}
        providerLabel={label}
        refresh={providerRefresh}
        toggling={actions.togglingProviderId === entry.provider}
        onToggleEnabled={actions.setEnabled}
        canRemove={actions.canRemove(entry)}
        removing={actions.removing?.provider === entry.provider}
        onRemoved={onRemoved}
        onRemove={handleRemoveEntry}
        hasCustomModels={customModelCount > 0}
      />
    );
  } else if (problem) {
    body = <ProviderNotice message={t(problem)} />;
  } else if (isLoading && !entries) {
    body = <ProviderNotice message={t("settings.providers.loading")} />;
  } else {
    body = (
      <ProviderNotice
        message={t("settings.providers.detail.notFound")}
        testID="provider-detail-not-found"
      />
    );
  }

  return { label, subtitle, body };
}

function useDetailSections(
  serverId: string,
  entry: ProviderEntry,
  hasCustomModels: boolean,
  canRemove: boolean,
) {
  const { manageable } = useProviderAccess(serverId);
  const { config, readError } = useDaemonConfig(serverId);
  const field = config?.providerCredentials?.[entry.provider];

  const catalogEntry = useMemo(
    () => getAcpProviderCatalog().find((catalogItem) => catalogItem.id === entry.provider) ?? null,
    [entry.provider],
  );
  const sections = readDetailSections({
    status: entry.status,
    hasRetainedModels: Boolean(entry.models?.length),
    enabled: entry.enabled,
    hasInstallGuide: Boolean(catalogEntry?.install),
    hasCustomModels,
    canRemove: canRemove && manageable && !readError,
  });

  const missing = field?.required && !field.present;
  return {
    sections: { ...sections, diagnostics: sections.diagnostics && !field },
    catalogEntry,
    canManage: manageable && !readError && !!config,
    canInspect: entry.enabled && !missing,
    showError: entry.status === "error" && entry.error && !entry.models?.length && !missing,
  };
}

function ProviderDetailContent({
  serverId,
  entry,
  providerLabel,
  refresh,
  toggling,
  onToggleEnabled,
  canRemove,
  removing,
  onRemoved,
  onRemove,
  hasCustomModels,
}: {
  serverId: string;
  entry: ProviderEntry;
  providerLabel: string;
  refresh: ProviderRefresh;
  toggling: boolean;
  onToggleEnabled: (providerId: string, enabled: boolean) => void;
  canRemove: boolean;
  removing: boolean;
  onRemoved: () => void;
  onRemove: () => Promise<void>;
  hasCustomModels: boolean;
}) {
  const { t } = useTranslation();
  const [diagnosticOpen, setDiagnosticOpen] = useState(false);
  const codex = useCodexSetup(serverId, entry.provider);
  const { sections, catalogEntry, showError, canManage, canInspect } = useDetailSections(
    serverId,
    entry,
    hasCustomModels,
    canRemove,
  );
  const handleToggle = useCallback(
    (checked: boolean) => onToggleEnabled(entry.provider, checked),
    [entry.provider, onToggleEnabled],
  );
  const handleOpenDiagnostic = useCallback(() => setDiagnosticOpen(true), []);
  const handleCloseDiagnostic = useCallback(() => setDiagnosticOpen(false), []);
  const handleRemoveClick = useCallback(() => {
    void onRemove();
  }, [onRemove]);

  return (
    <div className="flex flex-col gap-5">
      {codex ? <CodexEditor key={codex.identity} {...codex} /> : null}
      {codex ? (
        <CodexVariables
          key={"env" + codex.identity}
          {...codex}
          disabled={codex.disabled || codex.editing}
        />
      ) : null}
      {showError ? (
        <div
          className="rounded-lg border border-destructive/40 bg-destructive/10 px-3.5 py-2.5"
          data-testid="provider-error-banner"
        >
          <span className="text-xs leading-relaxed text-destructive">{entry.error}</span>
        </div>
      ) : null}

      <SettingsCard>
        <SettingsRow label={t("settings.providers.detail.enabled")}>
          <div className="flex items-center gap-2">
            <ProviderControls
              serverId={serverId}
              entry={entry}
              label={providerLabel}
              onRemoved={onRemoved}
            />
            <Switch
              size="sm"
              checked={entry.enabled}
              disabled={toggling || removing || !canManage}
              onCheckedChange={handleToggle}
            />
          </div>
        </SettingsRow>
        {sections.statusCheck ? <StatusCheckRow entry={entry} refresh={refresh} /> : null}
      </SettingsCard>

      {sections.installGuide && catalogEntry?.install ? (
        <SettingsSection title={t("settings.providers.detail.setup")}>
          <SettingsCard>
            <div className="flex flex-col gap-1.5 px-4 py-3" data-testid="provider-install-hint">
              <span className="text-xs text-muted-foreground">
                {t("settings.providers.installHint")}
              </span>
              <code
                className="rounded-sm bg-muted/60 px-2 py-1 font-mono text-xs text-foreground select-all"
                data-pmono=""
              >
                {catalogEntry.install}
              </code>
            </div>
          </SettingsCard>
        </SettingsSection>
      ) : null}

      <ProviderCredentialControl serverId={serverId} provider={entry.provider} />
      <ProviderInstallationSection
        serverId={serverId}
        provider={entry.provider}
        enabled={canInspect}
      />
      <ProviderAccountUsage serverId={serverId} provider={entry.provider} />

      {sections.models ? (
        <ProviderModels
          serverId={serverId}
          entry={entry}
          refresh={sections.discoveredModels ? refresh : null}
        />
      ) : null}

      {TERMINAL_AGENT_HOOK_PROVIDERS.some(
        (candidate) => candidate.id === (entry.provider as TerminalAgentHookProviderId),
      ) ? (
        <ProviderTerminalIntegration
          serverId={serverId}
          provider={entry.provider as TerminalAgentHookProviderId}
        />
      ) : null}

      {sections.diagnostics || sections.remove ? (
        <SettingsCard>
          {sections.diagnostics ? (
            <SettingsDetailRow
              label={t("settings.providers.detail.diagnostics")}
              onPress={handleOpenDiagnostic}
              testID="provider-open-diagnostic"
            />
          ) : null}
          {sections.remove ? (
            <SettingsRow label={t("settings.providers.detail.removeLabel")}>
              <Button
                variant="destructive"
                size="sm"
                type="button"
                disabled={removing}
                onClick={handleRemoveClick}
                aria-label={t("settings.providers.remove.action", { name: providerLabel })}
                data-testid="provider-remove"
              >
                {removing ? <Spinner className="size-3.5" data-icon="inline-start" /> : null}
                {t("settings.providers.detail.removeAction")}
              </Button>
            </SettingsRow>
          ) : null}
        </SettingsCard>
      ) : null}

      <DiagnosticSheet
        serverId={serverId}
        provider={entry.provider}
        visible={diagnosticOpen}
        onClose={handleCloseDiagnostic}
      />
    </div>
  );
}

function StatusCheckRow({ entry, refresh }: { entry: ProviderEntry; refresh: ProviderRefresh }) {
  const { t } = useTranslation();
  const checked = useCheckedLabel(refresh);
  let status: string;
  if (entry.status === "unavailable") {
    status = t("settings.providers.status.notDetected");
  } else if (entry.status === "error") {
    status = t("settings.providers.status.checkFailed");
  } else {
    status = t("settings.providers.status.checking");
  }
  return (
    <SettingsRow label={status} hint={checked} testID="provider-status-check">
      <ProviderRefreshButton refresh={refresh} form="labelled" />
    </SettingsRow>
  );
}
