import { Button } from "@/ui/button";
import type { Theme } from "@/styles/theme";
// Port of archive/expo-app:packages/app/src/screens/settings/providers-section.tsx: the provider list and the add-provider section; DOM view.
// Converted from the Expo file by archive/expo-app:web/scripts/port/providers-section.py; edit it directly.
import { useCallback, useMemo, useRef, useState, type KeyboardEvent, type MouseEvent } from "react";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import type { AgentProvider } from "@bytetrue/protocol/agent-types";
import { useIsCompactFormFactor } from "@/constants/layout";
import { useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { useProvidersSnapshot } from "@/hooks/use-providers-snapshot";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { buildProviderDefinitions } from "@/utils/provider-definitions";
import { AcpOnboardingCopyPrompt } from "@/settings/acp-onboarding-copy-prompt";
import { ProviderCatalogList } from "@/settings/provider-catalog-list";
import {
  buildAcpProviderConfigPatch,
  type AcpProviderCatalogItem,
} from "@/settings/use-acp-provider-catalog";
import { useToast } from "@/contexts/toast-context";
import { getProviderIcon } from "@/widgets/provider-icons";
import { Spinner } from "@/ui/spinner";
import { Switch } from "@/ui/switch";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { useProviderSettingsStore } from "@/settings/provider-settings-store";
import { confirmDialog } from "@/utils/confirm-dialog";
import { filterSelectableModels } from "@/provider-selection/model-catalog";
import { ChevronRight, MoreHorizontal, Trash2 } from "lucide-react";
import { useThemeObject } from "@/app/theme-object";
import { showAlert } from "@/platform/alert";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/ui/dropdown-menu";
import { keepFocusElsewhere } from "@/platform/menu-focus";
import { Item, ItemGroup, ItemTitle } from "@/ui/item";

type ProviderDefinition = ReturnType<typeof buildProviderDefinitions>[number];
type ProviderEntry = NonNullable<ReturnType<typeof useProvidersSnapshot>["entries"]>[number];

type StatusTone = "success" | "warning" | "danger" | "muted" | "loading";

interface ProviderStatus {
  tone: StatusTone;
  label: string;
  modelCount: number | null;
}

function getProviderStatus(
  status: string,
  enabled: boolean,
  modelCount: number,
  t: TFunction,
): ProviderStatus {
  if (!enabled)
    return { tone: "muted", label: t("settings.providers.statuses.disabled"), modelCount: null };
  if (status === "loading") {
    return { tone: "loading", label: t("settings.providers.statuses.loading"), modelCount: null };
  }
  if (status === "error") {
    return { tone: "danger", label: t("settings.providers.statuses.error"), modelCount: null };
  }
  if (status === "ready") {
    return {
      tone: "success",
      label: t("settings.providers.statuses.available"),
      modelCount: modelCount > 0 ? modelCount : null,
    };
  }
  return {
    tone: "warning",
    label: t("settings.providers.statuses.notInstalled"),
    modelCount: null,
  };
}

interface ProviderRowProps {
  serverId: string;
  def: ProviderDefinition;
  entry: ProviderEntry;
  enabled: boolean;
  isToggling: boolean;
  isRemoving: boolean;
  canRemove: boolean;
  onPress: (providerId: string) => void;
  onToggleEnabled: (providerId: string, enabled: boolean) => void;
  onRemove: (providerId: string, providerLabel: string) => void;
}

// The row opens the provider's settings; its switch and menu must not.
function stopClickPropagation(event: MouseEvent) {
  event.stopPropagation();
}

const SECTION_SPACING = { marginBottom: 16 };
const ADD_PROVIDER_SPACING = { marginTop: 16 };

interface ProviderActionsMenuProps {
  providerId: string;
  providerLabel: string;
  isRemoving: boolean;
  iconSize: number;
  dangerColor: string;
  onRemove: (providerId: string, providerLabel: string) => void;
}

function ProviderActionsMenu({
  providerId,
  providerLabel,
  isRemoving,
  iconSize,
  dangerColor,
  onRemove,
}: ProviderActionsMenuProps) {
  const { t } = useTranslation();
  const handleRemove = useCallback(() => {
    onRemove(providerId, providerLabel);
  }, [onRemove, providerId, providerLabel]);
  const trashLeading = useMemo(() => <Trash2 size={16} color={dangerColor} />, [dangerColor]);

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          variant="ghost"
          size="icon-sm"
          disabled={isRemoving}
          aria-label={t("settings.providers.actions.menu", { name: providerLabel })}
          data-testid={`provider-actions-${providerId}`}
        >
          <MoreHorizontal size={iconSize} />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-[220px]" onCloseAutoFocus={keepFocusElsewhere}>
        <DropdownMenuItem
          variant="destructive"
          disabled={isRemoving}
          onSelect={handleRemove}
          data-testid={`provider-remove-${providerId}`}
        >
          {isRemoving ? <Spinner /> : trashLeading}
          {isRemoving
            ? t("settings.providers.actions.removing")
            : t("settings.providers.actions.remove")}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function ProviderRow({
  serverId,
  def,
  entry,
  enabled,
  isToggling,
  isRemoving,
  canRemove,
  onPress,
  onToggleEnabled,
  onRemove,
}: ProviderRowProps) {
  const { t } = useTranslation();
  const theme = useThemeObject();
  const isCompact = useIsCompactFormFactor();
  const ProviderIcon = getProviderIcon(def.id, serverId);
  const providerError =
    enabled &&
    entry.status === "error" &&
    typeof entry.error === "string" &&
    entry.error.trim().length > 0
      ? entry.error.trim()
      : null;
  const modelCount = filterSelectableModels(entry.models ?? null)?.length ?? 0;
  const providerStatus = getProviderStatus(entry.status, enabled, modelCount, t);

  const handlePress = useCallback(() => {
    onPress(def.id);
  }, [def.id, onPress]);
  const handleKeyDown = useCallback(
    (event: KeyboardEvent<HTMLDivElement>) => {
      if (event.target !== event.currentTarget || (event.key !== "Enter" && event.key !== " ")) {
        return;
      }
      event.preventDefault();
      handlePress();
    },
    [handlePress],
  );
  const handleToggleValueChange = useCallback(
    (value: boolean) => {
      onToggleEnabled(def.id, value);
    },
    [def.id, onToggleEnabled],
  );

  return (
    <Item
      variant="outline"
      role="button"
      tabIndex={0}
      className="group/provider min-h-14 cursor-pointer gap-3 hover:bg-muted active:bg-accent"
      onClick={handlePress}
      onKeyDown={handleKeyDown}
      aria-label={t("settings.providers.providerDetails", { name: def.label })}
    >
      <div className="flex flex-1 flex-row items-center gap-2">
        <ChevronRight
          size={theme.iconSize.sm}
          className="shrink-0 text-muted-foreground group-hover/provider:text-foreground"
        />
        <ProviderIcon size={theme.iconSize.md} color={theme.colors.foreground} />
        <div className="min-w-0 flex-1">
          <div className="flex flex-row items-center gap-2">
            <ItemTitle className="truncate">{def.label}</ItemTitle>
            {!isCompact ? (
              <span className="text-sm leading-[normal] text-muted-foreground">·</span>
            ) : null}
            <StatusIndicator status={providerStatus} compact={isCompact} />
          </div>
          {providerError && !isCompact ? (
            <span className="mt-1 line-clamp-3 text-xs leading-[normal] text-red-300">
              {providerError}
            </span>
          ) : null}
        </div>
      </div>
      <div className="flex flex-row items-center gap-1" onClick={stopClickPropagation}>
        <Switch
          checked={enabled}
          onCheckedChange={handleToggleValueChange}
          disabled={isToggling || isRemoving}
          aria-label={t("settings.providers.enableProvider", { name: def.label })}
        />
        <div className="size-8">
          {canRemove ? (
            <ProviderActionsMenu
              providerId={def.id}
              providerLabel={def.label}
              isRemoving={isRemoving}
              iconSize={theme.iconSize.sm}
              dangerColor={theme.colors.statusDanger}
              onRemove={onRemove}
            />
          ) : null}
        </div>
      </div>
    </Item>
  );
}

function getDotColor(tone: StatusTone, theme: Theme): string {
  switch (tone) {
    case "success":
      return theme.colors.statusSuccess;
    case "warning":
      return theme.colors.statusWarning;
    case "danger":
      return theme.colors.statusDanger;
    default:
      return theme.colors.foregroundMuted;
  }
}

function StatusIndicator({ status, compact }: { status: ProviderStatus; compact: boolean }) {
  const { t } = useTranslation();
  const theme = useThemeObject();
  const dotStyle = useMemo(
    () => ({ backgroundColor: getDotColor(status.tone, theme) }),
    [status.tone, theme],
  );

  return (
    <div className="flex flex-row items-center gap-1.5">
      {status.tone === "loading" ? (
        <Spinner className="size-2.5 text-muted-foreground" />
      ) : (
        <span className="size-2 shrink-0 rounded-full" style={dotStyle} />
      )}
      {!compact ? (
        <>
          <span className="text-sm leading-[normal] text-muted-foreground">{status.label}</span>
          {status.modelCount !== null ? (
            <>
              <span className="text-sm leading-[normal] text-muted-foreground">·</span>
              <span className="text-sm leading-[normal] text-muted-foreground">
                {status.modelCount === 1
                  ? t("settings.providers.models.one")
                  : t("settings.providers.models.many", { count: status.modelCount })}
              </span>
            </>
          ) : null}
        </>
      ) : null}
    </div>
  );
}

export interface ProvidersSectionProps {
  serverId: string;
}

/**
 * The provider list. Collapses when closed because it is the longest block on
 * the Agents page and the agent-configuration sections below it are what people
 * come here for; the collapsed summary keeps the count and the enabled state
 * legible so nothing is hidden that is worth seeing at a glance.
 */
export function ProvidersSection({ serverId }: ProvidersSectionProps) {
  const { t } = useTranslation();
  const isConnected = useHostRuntimeIsConnected(serverId);
  const { entries, isLoading } = useProvidersSnapshot(serverId);
  const { patchConfig } = useDaemonConfig(serverId);
  const openProviderSettings = useProviderSettingsStore((state) => state.open);
  const [pendingProviderId, setPendingProviderId] = useState<string | null>(null);
  const [removingProviderId, setRemovingProviderId] = useState<string | null>(null);
  const removingProviderIdRef = useRef<string | null>(null);

  const providerDefinitions = useMemo(() => buildProviderDefinitions(entries), [entries]);
  const hasServer = serverId.length > 0;

  const enabledCount = useMemo(
    () =>
      providerDefinitions.filter((def) => {
        const entry = entries?.find((candidate) => candidate.provider === def.id);
        return entry && (entry.enabled ?? true);
      }).length,
    [providerDefinitions, entries],
  );
  const collapsedSummary =
    providerDefinitions.length > 0
      ? t("settings.providers.enabledSummary", {
          enabled: enabledCount,
          total: providerDefinitions.length,
        })
      : undefined;

  const handleOpenProviderSettings = useCallback(
    (providerId: string) => {
      openProviderSettings({ serverId, provider: providerId });
    },
    [openProviderSettings, serverId],
  );

  const handleToggleEnabled = useCallback(
    async (providerId: string, enabled: boolean) => {
      setPendingProviderId(providerId);
      try {
        await patchConfig({ providers: { [providerId]: { enabled } } });
      } catch (error) {
        showAlert(
          t("settings.providers.updateErrorTitle"),
          error instanceof Error ? error.message : String(error),
        );
      } finally {
        setPendingProviderId((current) => (current === providerId ? null : current));
      }
    },
    [patchConfig, t],
  );

  const handleRemoveProvider = useCallback(
    async (providerId: string, providerLabel: string) => {
      if (removingProviderIdRef.current) return;
      removingProviderIdRef.current = providerId;
      setRemovingProviderId(providerId);
      try {
        const confirmed = await confirmDialog({
          title: t("settings.providers.remove.confirmTitle", { name: providerLabel }),
          message: t("settings.providers.remove.confirmMessage"),
          confirmLabel: t("settings.providers.remove.confirm"),
          destructive: true,
        });
        if (!confirmed) {
          return;
        }

        await patchConfig({ removeProviders: [providerId] });
      } catch (error) {
        showAlert(
          t("settings.providers.remove.errorTitle"),
          error instanceof Error ? error.message : String(error),
        );
      } finally {
        if (removingProviderIdRef.current === providerId) {
          removingProviderIdRef.current = null;
        }
        setRemovingProviderId((current) => (current === providerId ? null : current));
      }
    },
    [patchConfig, t],
  );

  return (
    <SettingsSection
      title={t("settings.providers.title")}
      testID="host-page-providers-card"
      style={SECTION_SPACING}
      collapsible
      collapsedSummary={collapsedSummary}
    >
      {!hasServer || !isConnected ? (
        <ItemGroup className="items-center p-4">
          <span className="text-sm leading-[normal] text-muted-foreground">
            {t("settings.providers.unavailable")}
          </span>
        </ItemGroup>
      ) : null}
      {hasServer && isConnected && isLoading ? (
        <ItemGroup className="items-center p-4">
          <span className="text-sm leading-[normal] text-muted-foreground">
            {t("settings.providers.loading")}
          </span>
        </ItemGroup>
      ) : null}
      {hasServer && isConnected && !isLoading && providerDefinitions.length > 0 ? (
        <ItemGroup>
          {providerDefinitions.map((def) => {
            const entry = entries?.find((candidate) => candidate.provider === def.id);
            if (!entry) return null;
            return (
              <ProviderRow
                key={def.id}
                serverId={serverId}
                def={def}
                entry={entry}
                enabled={entry.enabled ?? true}
                isToggling={pendingProviderId === def.id}
                isRemoving={removingProviderId === def.id}
                canRemove={entry.source === "custom"}
                onPress={handleOpenProviderSettings}
                onToggleEnabled={handleToggleEnabled}
                onRemove={handleRemoveProvider}
              />
            );
          })}
        </ItemGroup>
      ) : null}
    </SettingsSection>
  );
}

export function AddProviderSection({ serverId }: ProvidersSectionProps) {
  const { t } = useTranslation();
  const toast = useToast();
  const openProviderSettings = useProviderSettingsStore((state) => state.open);
  const { refresh } = useProvidersSnapshot(serverId);
  const { patchConfig } = useDaemonConfig(serverId);
  const isConnected = useHostRuntimeIsConnected(serverId);
  const hasServer = serverId.length > 0;
  const [installingProviderId, setInstallingProviderId] = useState<string | null>(null);
  const installingRef = useRef(false);

  const installProvider = useCallback(
    async (entry: AcpProviderCatalogItem) => {
      if (installingRef.current) return;
      installingRef.current = true;
      setInstallingProviderId(entry.id);
      try {
        const saved = await patchConfig(buildAcpProviderConfigPatch(entry));
        if (!saved) throw new Error(t("workspace.terminal.hostDisconnected"));
        await refresh([entry.id as AgentProvider]);
        openProviderSettings({ serverId, provider: entry.id });
      } catch (error) {
        toast.error(error instanceof Error ? error.message : t("settings.providers.addErrorTitle"));
      } finally {
        installingRef.current = false;
        setInstallingProviderId(null);
      }
    },
    [openProviderSettings, patchConfig, refresh, serverId, t, toast],
  );

  if (!hasServer || !isConnected) {
    return null;
  }

  return (
    <SettingsSection
      title={t("settings.providers.addProvider")}
      testID="host-page-add-provider-card"
      style={ADD_PROVIDER_SPACING}
      collapsible
      defaultCollapsed
    >
      <div className="space-y-6">
        <ProviderCatalogList
          serverId={serverId}
          installingProviderId={installingProviderId}
          onInstall={installProvider}
        />
        <AcpOnboardingCopyPrompt serverId={serverId} />
      </div>
    </SettingsSection>
  );
}
