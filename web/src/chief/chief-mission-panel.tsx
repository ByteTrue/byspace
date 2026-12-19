import { useRouter } from "@/platform/navigation";
import { Badge } from "@/ui/badge";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";
import type { ProviderSnapshotEntry } from "@/protocol/agent-types";
import type { ChiefRuntimeStatus } from "@/protocol/messages";
import { formatThinkingOptionLabel } from "@/agent-controls/labels";
import { useProvidersSnapshot } from "@/hooks/use-providers-snapshot";
import {
  buildSelectableProviderSelectorProviders,
  resolveSelectedModelLabel,
} from "@/provider-selection/provider-selection";
import { cn } from "cn";
import { Heart, Moon, RefreshCw, Send, Settings, Sparkles } from "lucide-react";
import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";
import { useChiefStatus } from "./use-chief-missions";

export interface ChiefMissionPanelProps {
  serverId: string;
  workspaceId?: string;
  chiefAgentId?: string;
  agentId?: string;
  onSelectAgent?: (agentId: string) => void;
}

function resolveTelegramBadgeClass(status: ChiefRuntimeStatus | null): string {
  if (status?.telegram?.connected) {
    return "text-status-success";
  }
  if (status?.telegram?.configured) {
    return "text-status-warning";
  }
  return "text-muted-foreground";
}

function resolveTelegramBadgeLabel(
  status: ChiefRuntimeStatus | null,
  t: (key: string) => string,
): string {
  if (!status?.telegram?.connected) {
    return t("chief.statusBar.telegramDisconnected");
  }
  const botUsername = status.telegram.botUsername?.trim();
  if (botUsername) {
    return `@${botUsername}`;
  }
  return t("chief.statusBar.telegramConnected");
}

function resolveProviderLabel(provider: string, entry: ProviderSnapshotEntry | undefined): string {
  if (!provider) return "PI";
  return (entry?.label?.trim() || provider).toUpperCase();
}

function resolveBadgeModelLabel(
  provider: string,
  model: string,
  entries: ProviderSnapshotEntry[] | undefined,
  entry: ProviderSnapshotEntry | undefined,
  isLoading: boolean,
  fallback: string,
): string {
  if (!provider || !entry || isLoading) {
    return model.trim() || fallback;
  }
  const providers = buildSelectableProviderSelectorProviders(entries, {
    selectedProvider: provider,
  });
  return (
    resolveSelectedModelLabel({
      providers,
      selectedProvider: provider,
      selectedModel: model,
      isLoading: false,
    }) || fallback
  );
}

function resolveBadgeThinkingLabel(
  thinkingOptionId: string | null | undefined,
  model: string,
  entry: ProviderSnapshotEntry | undefined,
): string {
  if (!thinkingOptionId) return "";
  const models = entry?.models;
  const selectedModelId = model.trim();
  const selectedModel =
    models?.find((candidate) => candidate.id === selectedModelId) ??
    models?.find((candidate) => candidate.isDefault) ??
    models?.[0];
  const label = selectedModel?.thinkingOptions?.find(
    (option) => option.id === thinkingOptionId,
  )?.label;
  return ` (${formatThinkingOptionLabel({
    id: thinkingOptionId,
    ...(label ? { label } : {}),
  })})`;
}

function resolveProviderBadgeText(
  status: ChiefRuntimeStatus | null,
  entries: ProviderSnapshotEntry[] | undefined,
  isLoading: boolean,
  defaultModelText: string,
): string {
  const provider = status?.provider?.trim() ?? "";
  const model = status?.model ?? "";
  const entry = provider
    ? entries?.find((candidate) => candidate.provider === provider)
    : undefined;
  const providerLabel = resolveProviderLabel(provider, entry);
  const modelLabel = resolveBadgeModelLabel(
    provider,
    model,
    entries,
    entry,
    isLoading,
    defaultModelText,
  );
  const thinkingLabel = resolveBadgeThinkingLabel(status?.thinkingOptionId, model, entry);
  return `${providerLabel} · ${modelLabel}${thinkingLabel}`;
}

export function ChiefMissionPanel({ serverId }: ChiefMissionPanelProps) {
  const { t } = useTranslation();
  const router = useRouter();
  const { status, isLoading, trigger, refresh } = useChiefStatus({
    serverId,
    enabled: Boolean(serverId),
  });
  const { entries: providerEntries, isLoading: providersLoading } = useProvidersSnapshot(serverId, {
    cwd: status?.workspaceDir ?? null,
  });
  const [busyAction, setBusyAction] = useState<string | null>(null);
  const [feedback, setFeedback] = useState<{ text: string; isError: boolean } | null>(null);

  const handleAction = useCallback(
    async (action: "heartbeat" | "dream" | "sync_context") => {
      setBusyAction(action);
      setFeedback(null);
      try {
        const res = await trigger(action);
        if (res.error) {
          setFeedback({ text: res.error, isError: true });
        } else if (res.message) {
          setFeedback({ text: res.message, isError: false });
        }
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        setFeedback({ text: msg, isError: true });
      } finally {
        setBusyAction(null);
      }
    },
    [trigger],
  );

  const handleTriggerHeartbeat = useCallback(() => {
    void handleAction("heartbeat");
  }, [handleAction]);

  const handleTriggerDream = useCallback(() => {
    void handleAction("dream");
  }, [handleAction]);

  const handleRefreshStatus = useCallback(() => {
    void refresh();
  }, [refresh]);

  const handleOpenChiefSettings = useCallback(() => {
    router.push(`/settings/hosts/${encodeURIComponent(serverId)}/agents`);
  }, [router, serverId]);

  const cronCount = status?.cronJobs?.length ?? 0;
  const isBusy = busyAction !== null;

  return (
    <div
      data-testid="chief-status-panel"
      className="border-b border-border/60 bg-muted/20 px-3 py-1.5"
    >
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
        <div className="flex flex-wrap items-center gap-2 text-muted-foreground">
          <span className="inline-flex items-center gap-1.5 font-medium text-foreground">
            <Sparkles className="size-3.5 text-primary" />
            <span>{t("chief.statusBar.title")}</span>
          </span>
          <Badge variant="secondary">
            {resolveProviderBadgeText(
              status,
              providerEntries,
              providersLoading,
              t("chief.statusBar.defaultModel"),
            )}
          </Badge>
          <Badge variant="secondary" className={resolveTelegramBadgeClass(status)}>
            <Send className="size-3" />
            {resolveTelegramBadgeLabel(status, t)}
          </Badge>
          {cronCount > 0 ? (
            <Badge variant="secondary" className="text-muted-foreground">
              {t("chief.statusBar.cronCount", { count: cronCount })}
            </Badge>
          ) : null}
          {feedback ? (
            <span
              className={cn(
                "text-xs",
                feedback.isError ? "text-destructive" : "text-muted-foreground",
              )}
            >
              {feedback.text}
            </span>
          ) : null}
        </div>

        <div className="flex items-center gap-1">
          <Button
            type="button"
            variant="ghost"
            size="xs"
            data-testid="chief-trigger-heartbeat"
            disabled={isBusy}
            onClick={handleTriggerHeartbeat}
            title={t("chief.actions.triggerHeartbeat")}
            className="text-muted-foreground hover:text-foreground"
          >
            <Heart className="size-3" />
            <span>{t("chief.actions.triggerHeartbeat")}</span>
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            data-testid="chief-trigger-dream"
            disabled={isBusy}
            onClick={handleTriggerDream}
            title={t("chief.actions.triggerDream")}
            className="text-muted-foreground hover:text-foreground"
          >
            <Moon className="size-3" />
            <span>{t("chief.actions.triggerDream")}</span>
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            data-testid="chief-refresh-status"
            disabled={isBusy || isLoading}
            onClick={handleRefreshStatus}
            title={t("chief.actions.refresh")}
            className="text-muted-foreground hover:text-foreground"
          >
            {isLoading ? <Spinner className="size-3" /> : <RefreshCw className="size-3" />}
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            data-testid="chief-open-settings"
            onClick={handleOpenChiefSettings}
            title={t("chief.actions.openSettings")}
            className="text-muted-foreground hover:text-foreground"
          >
            <Settings className="size-3" />
            <span>{t("chief.actions.openSettings")}</span>
          </Button>
        </div>
      </div>
    </div>
  );
}
