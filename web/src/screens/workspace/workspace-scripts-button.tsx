// Port of archive/expo-app:packages/app/src/screens/workspace/workspace-scripts-button.tsx: the header's
// Scripts button and its panel (each script with run/stop/restart/view, services with their URL).
// Same mutations, restart model and test IDs. The panel is a popover rather than a menu: its rows
// hold several buttons each, which a menu's single-item focus model hides from the keyboard.
import * as Clipboard from "@/platform/clipboard";
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent,
  type ReactElement,
} from "react";
import { useMutation } from "@tanstack/react-query";
import {
  ChevronDown,
  Copy,
  Eye,
  Globe,
  Play,
  RotateCw,
  Square,
  SquareTerminal,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/ui/tooltip";
import { useToast } from "@/contexts/toast-context";
import { useHostRuntimeSnapshot } from "@/runtime/host-runtime";
import type { WorkspaceDescriptor } from "@/stores/session-store";
import { useSessionStore } from "@/stores/session-store";
import { openServiceUrl } from "@/screens/workspace/open-service-url";
import { resolveWorkspaceScriptLink } from "@/screens/workspace/workspace-script-links";
import type { TunnelProviderInfo } from "@/protocol/tunnels";
import { cn } from "cn";
import { Popover, PopoverContent, PopoverTrigger } from "@/ui/popover";
import { Button } from "@/ui/button";

type RowActionIcon = "copy" | "open" | "restart" | "start" | "stop" | "terminal";
type ScriptDescriptor = WorkspaceDescriptor["scripts"][number];
type ActiveConnection = NonNullable<ReturnType<typeof useHostRuntimeSnapshot>>["activeConnection"];

interface WorkspaceScriptsButtonProps {
  controls: WorkspaceScriptControls;
  hideLabels?: boolean;
  /** Icon-only header actions are unframed, like the icons beside them. */
  ghost?: boolean;
  /** shadcn's Button size for the trigger; default is the standalone size. */
  size?: "default" | "sm";
  presentation?: "split" | "ghost";
}

interface TunnelPanelState {
  menuOpen: boolean;
  loading: boolean;
  error: string | null;
  pending: boolean;
  providers: readonly TunnelProviderInfo[] | null;
}

const EMPTY_TUNNEL_PANEL: TunnelPanelState = {
  menuOpen: false,
  loading: false,
  error: null,
  pending: false,
  providers: null,
};

/** Closes the scripts panel; actions that leave it (open, copy) call it first, as the Expo app does. */
const ClosePanelContext = createContext<() => void>(() => undefined);

const ROW_ICONS = {
  copy: { Icon: Copy, size: 11 },
  open: { Icon: Eye, size: 12 },
  restart: { Icon: RotateCw, size: 11 },
  start: { Icon: Play, size: 11 },
  stop: { Icon: Square, size: 11 },
  terminal: { Icon: SquareTerminal, size: 12 },
} as const;

function errorMessageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function ScriptRowActionButton({
  accessibilityLabel,
  disabled,
  icon,
  onPress,
  testID,
  tooltipLabel,
}: {
  accessibilityLabel: string;
  disabled?: boolean;
  icon: RowActionIcon;
  onPress: () => void;
  testID: string;
  tooltipLabel: string;
}): ReactElement {
  const { Icon, size } = ROW_ICONS[icon];
  const handleClick = useCallback(
    (event: MouseEvent) => {
      event.stopPropagation();
      onPress();
    },
    [onPress],
  );
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          variant="ghost"
          size="icon-xs"
          type="button"
          aria-label={accessibilityLabel}
          data-testid={testID}
          disabled={disabled}
          onClick={handleClick}
        >
          <Icon size={size} fill={icon === "start" ? "transparent" : undefined} />
        </Button>
      </TooltipTrigger>
      <TooltipContent data-testid={`${testID}-tooltip`} side="top">
        {tooltipLabel}
      </TooltipContent>
    </Tooltip>
  );
}

function ServiceLinkRow({
  link,
  scriptName,
  onCopy,
}: {
  link: { label: string; url: string };
  scriptName: string;
  onCopy: (url: string, label: string) => void;
}): ReactElement {
  const { t } = useTranslation();
  const closePanel = useContext(ClosePanelContext);
  const { label, url } = link;
  const handleCopy = useCallback(() => {
    closePanel();
    onCopy(url, label);
  }, [closePanel, label, onCopy, url]);
  return (
    <div className="flex min-h-[18px] items-center gap-2 py-0.5">
      <div className="flex min-w-0 flex-1 items-center gap-2">
        <span className="size-3.5" />
        <span className="min-w-0 shrink truncate text-xs leading-[14px] text-muted-foreground">
          {label}
        </span>
      </div>
      <ScriptRowActionButton
        accessibilityLabel={t("workspace.scripts.accessibility.copyUrl", { scriptName })}
        testID={`workspace-scripts-copy-${scriptName}`}
        icon="copy"
        onPress={handleCopy}
        tooltipLabel={t("workspace.scripts.actions.copyUrl")}
      />
    </div>
  );
}

function ExitCodeBadge({ code }: { code: number }): ReactElement {
  const { t } = useTranslation();
  return (
    <span
      className={cn(
        "rounded-[2px] bg-muted px-1.5 py-px text-[10px] leading-3 font-medium text-muted-foreground",
        code !== 0 && "text-red-300",
      )}
    >
      {t("workspace.scripts.states.exitCode", { code })}
    </span>
  );
}

function scriptIconClass(script: ScriptDescriptor, isService: boolean, isRunning: boolean): string {
  if (!isRunning) return "text-muted-foreground";
  if (isService && script.health === "healthy") return "text-green-500";
  if (isService && script.health === "unhealthy") return "text-red-500";
  return "text-blue-500";
}

function providerDocsURL(provider: TunnelProviderInfo): string | null {
  if (provider.docsUrl) return provider.docsUrl;
  if (provider.availability.status === "unavailable") {
    return provider.availability.installUrl ?? null;
  }
  return null;
}

function providerUnavailableReason(provider: TunnelProviderInfo): string | null {
  if (provider.availability.status !== "unavailable") return null;
  const parts = [provider.availability.reason, provider.availability.fixHint].filter(
    (part): part is string => Boolean(part && part.trim()),
  );
  return parts.join(" — ") || null;
}

function TunnelProviderRow({
  provider,
  scriptName,
  pending,
  onOpen,
}: {
  provider: TunnelProviderInfo;
  scriptName: string;
  pending: boolean;
  onOpen: (scriptName: string, providerId: string) => void;
}): ReactElement {
  const { t } = useTranslation();
  const available = provider.availability.status === "available";
  const reason = providerUnavailableReason(provider);
  const docsURL = providerDocsURL(provider);
  const handleClick = useCallback(() => {
    onOpen(scriptName, provider.id);
  }, [onOpen, provider.id, scriptName]);
  return (
    <div className="flex flex-col gap-1">
      <Button
        type="button"
        variant="ghost"
        size="xs"
        disabled={!available || pending}
        className="justify-between"
        data-testid={`workspace-scripts-tunnel-provider-${scriptName}-${provider.id}`}
        onClick={handleClick}
      >
        <span>{provider.label}</span>
        {available ? null : (
          <span className="text-muted-foreground">{t("tunnels.unavailable")}</span>
        )}
      </Button>
      {reason ? (
        <span
          className="px-1 text-xs leading-[normal] text-muted-foreground"
          data-testid={`workspace-scripts-tunnel-provider-reason-${scriptName}-${provider.id}`}
        >
          {reason}
        </span>
      ) : null}
      {!available && docsURL ? (
        <a
          href={docsURL}
          target="_blank"
          rel="noreferrer"
          className="px-1 text-xs text-primary underline"
          data-testid={`workspace-scripts-tunnel-provider-docs-${scriptName}-${provider.id}`}
        >
          {t("workspace.scripts.tunnel.docs")}
        </a>
      ) : null}
    </div>
  );
}

function TunnelProvidersPanel({
  scriptName,
  panel,
  onRetry,
  onOpen,
}: {
  scriptName: string;
  panel: TunnelPanelState;
  onRetry: (scriptName: string) => void;
  onOpen: (scriptName: string, providerId: string) => void;
}): ReactElement {
  const { t } = useTranslation();
  const handleRetry = useCallback(() => onRetry(scriptName), [onRetry, scriptName]);
  if (panel.loading) {
    return (
      <span
        className="text-xs text-muted-foreground"
        data-testid={`workspace-scripts-tunnel-loading-${scriptName}`}
      >
        {t("tunnels.loadingProviders")}
      </span>
    );
  }
  if (panel.error) {
    return (
      <div className="flex flex-col gap-1">
        <span
          className="text-xs text-destructive"
          data-testid={`workspace-scripts-tunnel-error-${scriptName}`}
        >
          {panel.error}
        </span>
        <Button
          type="button"
          variant="outline"
          size="xs"
          data-testid={`workspace-scripts-tunnel-retry-${scriptName}`}
          onClick={handleRetry}
        >
          {t("workspace.scripts.tunnel.retry")}
        </Button>
      </div>
    );
  }
  const providers = panel.providers ?? [];
  if (providers.length === 0) {
    return (
      <span
        className="text-xs text-muted-foreground"
        data-testid={`workspace-scripts-tunnel-empty-${scriptName}`}
      >
        {t("tunnels.noProviders")}
      </span>
    );
  }
  return (
    <div className="flex flex-col gap-1">
      {providers.map((provider) => (
        <TunnelProviderRow
          key={provider.id}
          provider={provider}
          scriptName={scriptName}
          pending={panel.pending}
          onOpen={onOpen}
        />
      ))}
    </div>
  );
}

function ActiveTunnelSection({
  scriptName,
  tunnelUrl,
  tunnelStability,
  tunnelError,
  pending,
  onClose,
  onCopy,
}: {
  scriptName: string;
  tunnelUrl: string;
  tunnelStability: ScriptDescriptor["tunnel"] extends infer T
    ? T extends { stability: infer S }
      ? S
      : never
    : never;
  tunnelError: string | null;
  pending: boolean;
  onClose: (scriptName: string) => void;
  onCopy: (scriptName: string, url: string) => void;
}): ReactElement {
  const { t } = useTranslation();
  const closePanel = useContext(ClosePanelContext);
  const handleClose = useCallback(() => onClose(scriptName), [onClose, scriptName]);
  const handleCopy = useCallback(
    () => onCopy(scriptName, tunnelUrl),
    [onCopy, scriptName, tunnelUrl],
  );
  const handleOpenServiceLink = useCallback(() => {
    closePanel();
    void openServiceUrl(tunnelUrl);
  }, [closePanel, tunnelUrl]);
  return (
    <div className="flex flex-col gap-1" data-testid={`workspace-scripts-tunnel-${scriptName}`}>
      <div className="flex items-center gap-2 text-xs">
        <a
          href={tunnelUrl}
          target="_blank"
          rel="noreferrer"
          onClick={handleOpenServiceLink}
          className="min-w-0 flex-1 truncate text-primary underline"
          data-testid={`workspace-scripts-tunnel-url-${scriptName}`}
        >
          {tunnelUrl}
        </a>
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          aria-label={t("workspace.scripts.tunnel.copy")}
          data-testid={`workspace-scripts-tunnel-copy-${scriptName}`}
          onClick={handleCopy}
        >
          <Copy size={11} />
        </Button>
        <Button
          type="button"
          variant="ghost"
          size="xs"
          data-testid={`workspace-scripts-tunnel-stop-${scriptName}`}
          onClick={handleClose}
          disabled={pending}
        >
          {t("workspace.scripts.tunnel.stop")}
        </Button>
      </div>
      {tunnelStability === "ephemeral" ? (
        <span
          className="text-xs leading-[normal] text-muted-foreground"
          data-testid={`workspace-scripts-tunnel-ephemeral-${scriptName}`}
        >
          {t("workspace.scripts.tunnel.ephemeral")}
        </span>
      ) : null}
      {tunnelError ? (
        <span
          className="text-xs text-destructive"
          data-testid={`workspace-scripts-tunnel-tunnel-error-${scriptName}`}
        >
          {tunnelError}
        </span>
      ) : null}
    </div>
  );
}

function InactiveTunnelSection({
  scriptName,
  tunnelState,
  tunnelError,
  panel,
  onOpenMenu,
  onOpen,
  onRetry,
}: {
  scriptName: string;
  tunnelState: string | null;
  tunnelError: string | null;
  panel: TunnelPanelState;
  onOpenMenu: (scriptName: string) => void;
  onOpen: (scriptName: string, providerId: string) => void;
  onRetry: (scriptName: string) => void;
}): ReactElement {
  const { t } = useTranslation();
  const isBusy = tunnelState === "connecting" || tunnelState === "reconnecting";
  const handleToggleMenu = useCallback(() => onOpenMenu(scriptName), [onOpenMenu, scriptName]);
  let actionLabel = t("workspace.scripts.tunnel.action");
  if (tunnelState === "connecting") actionLabel = t("workspace.scripts.tunnel.connecting");
  else if (tunnelState === "reconnecting") {
    actionLabel = t("workspace.scripts.tunnel.reconnecting");
  }
  return (
    <div className="flex flex-col gap-1" data-testid={`workspace-scripts-tunnel-${scriptName}`}>
      <div className="flex items-center gap-2">
        <Button
          type="button"
          variant="outline"
          size="xs"
          data-testid={`workspace-scripts-tunnel-action-${scriptName}`}
          onClick={handleToggleMenu}
          disabled={panel.pending || isBusy}
        >
          {actionLabel}
        </Button>
        {tunnelError ? (
          <span
            className="truncate text-xs text-destructive"
            data-testid={`workspace-scripts-tunnel-tunnel-error-${scriptName}`}
          >
            {tunnelError}
          </span>
        ) : null}
      </div>
      {panel.menuOpen ? (
        <div className="flex flex-col gap-1 rounded-md border border-border p-1">
          <TunnelProvidersPanel
            scriptName={scriptName}
            panel={panel}
            onRetry={onRetry}
            onOpen={onOpen}
          />
        </div>
      ) : null}
      {panel.error && !panel.menuOpen ? (
        <span
          className="text-xs text-destructive"
          data-testid={`workspace-scripts-tunnel-error-${scriptName}`}
        >
          {panel.error}
        </span>
      ) : null}
    </div>
  );
}

function ScriptTunnelSection({
  scriptName,
  tunnel,
  panel,
  onOpenMenu,
  onOpen,
  onClose,
  onCopy,
  onRetry,
}: {
  scriptName: string;
  tunnel: ScriptDescriptor["tunnel"] | null;
  panel: TunnelPanelState;
  onOpenMenu: (scriptName: string) => void;
  onOpen: (scriptName: string, providerId: string) => void;
  onClose: (scriptName: string) => void;
  onCopy: (scriptName: string, url: string) => void;
  onRetry: (scriptName: string) => void;
}): ReactElement {
  if (tunnel?.url) {
    return (
      <ActiveTunnelSection
        scriptName={scriptName}
        tunnelUrl={tunnel.url}
        tunnelStability={tunnel.stability}
        tunnelError={tunnel.error}
        pending={panel.pending}
        onClose={onClose}
        onCopy={onCopy}
      />
    );
  }
  return (
    <InactiveTunnelSection
      scriptName={scriptName}
      tunnelState={tunnel?.state ?? null}
      tunnelError={tunnel?.error ?? null}
      panel={panel}
      onOpenMenu={onOpenMenu}
      onOpen={onOpen}
      onRetry={onRetry}
    />
  );
}

function ScriptRow({
  script,
  liveTerminalIdSet,
  activeConnection,
  isStartPending,
  isStopPending,
  onStartScript,
  onStopScript,
  onRestartScript,
  onCopyUrl,
  onViewTerminal,
  tunnelsEnabled,
  tunnelPanel,
  onOpenTunnelMenu,
  onOpenTunnel,
  onCloseTunnel,
  onCopyTunnelUrl,
  onRetryTunnelProviders,
}: {
  script: ScriptDescriptor;
  liveTerminalIdSet: Set<string>;
  activeConnection: ActiveConnection | null;
  isStartPending: boolean;
  isStopPending: boolean;
  onStartScript: (scriptName: string) => void;
  onStopScript: (scriptName: string) => void;
  onRestartScript: (scriptName: string) => void;
  onCopyUrl: (url: string, label: string) => void;
  onViewTerminal?: (terminalId: string) => void;
  tunnelsEnabled: boolean;
  tunnelPanel: TunnelPanelState;
  onOpenTunnelMenu: (scriptName: string) => void;
  onOpenTunnel: (scriptName: string, providerId: string) => void;
  onCloseTunnel: (scriptName: string) => void;
  onCopyTunnelUrl: (scriptName: string, url: string) => void;
  onRetryTunnelProviders: (scriptName: string) => void;
}): ReactElement {
  const { t } = useTranslation();
  const closePanel = useContext(ClosePanelContext);
  const isRunning = script.lifecycle === "running";
  const isService = (script.type ?? "service") === "service";
  const exitCode = script.exitCode ?? null;
  const selectedLink = resolveWorkspaceScriptLink({ script, activeConnection });
  const liveTerminalId =
    script.terminalId && liveTerminalIdSet.has(script.terminalId) ? script.terminalId : null;
  const ScriptIcon = isService ? Globe : SquareTerminal;
  const name = script.scriptName;

  const handleOpenService = useCallback(() => {
    if (!selectedLink) return;
    closePanel();
    void openServiceUrl(selectedLink.url);
  }, [closePanel, selectedLink]);
  const handleView = useCallback(() => {
    if (!liveTerminalId) return;
    closePanel();
    onViewTerminal?.(liveTerminalId);
  }, [closePanel, liveTerminalId, onViewTerminal]);
  const handleRun = useCallback(() => onStartScript(name), [name, onStartScript]);
  const handleStop = useCallback(() => onStopScript(name), [name, onStopScript]);
  const handleRestart = useCallback(() => onRestartScript(name), [name, onRestartScript]);

  return (
    <div
      data-testid={`workspace-scripts-item-${name}`}
      aria-label={t("workspace.scripts.accessibility.script", { scriptName: name })}
    >
      <div className="flex min-h-7 items-center gap-2 px-3">
        <ScriptIcon
          size={14}
          className={cn("shrink-0", scriptIconClass(script, isService, isRunning))}
        />
        <span
          className={cn(
            "min-w-0 shrink truncate text-sm leading-[18px]",
            isRunning ? "text-foreground" : "text-muted-foreground",
          )}
        >
          {name}
        </span>
        {!isRunning && exitCode !== null ? <ExitCodeBadge code={exitCode} /> : null}
        <span className="min-w-0 flex-1" />
        {selectedLink ? (
          <ScriptRowActionButton
            accessibilityLabel={t("workspace.scripts.accessibility.openService", {
              scriptName: name,
            })}
            testID={`workspace-scripts-open-${name}`}
            icon="open"
            onPress={handleOpenService}
            tooltipLabel={t("workspace.scripts.actions.openService")}
          />
        ) : null}
        {isRunning && liveTerminalId ? (
          <ScriptRowActionButton
            accessibilityLabel={t("workspace.scripts.accessibility.viewTerminal", {
              scriptName: name,
            })}
            testID={`workspace-scripts-view-${name}`}
            icon="terminal"
            onPress={handleView}
            tooltipLabel={t("workspace.scripts.actions.view")}
          />
        ) : null}
        {isRunning ? (
          <ScriptRowActionButton
            accessibilityLabel={t("workspace.scripts.accessibility.restartScript", {
              scriptName: name,
            })}
            testID={`workspace-scripts-restart-${name}`}
            disabled={isStopPending}
            icon="restart"
            onPress={handleRestart}
            tooltipLabel={t("workspace.scripts.actions.restart")}
          />
        ) : null}
        {isRunning ? (
          <ScriptRowActionButton
            accessibilityLabel={t("workspace.scripts.accessibility.stopScript", {
              scriptName: name,
            })}
            testID={`workspace-scripts-stop-${name}`}
            disabled={isStopPending}
            icon="stop"
            onPress={handleStop}
            tooltipLabel={t("workspace.scripts.actions.stop")}
          />
        ) : (
          <ScriptRowActionButton
            accessibilityLabel={t("workspace.scripts.accessibility.runScript", {
              scriptName: name,
            })}
            testID={`workspace-scripts-start-${name}`}
            disabled={isStartPending}
            icon="start"
            onPress={handleRun}
            tooltipLabel={t("workspace.scripts.actions.run")}
          />
        )}
      </div>
      {selectedLink ? (
        <div className="mt-0.5 px-3">
          <ServiceLinkRow link={selectedLink} scriptName={name} onCopy={onCopyUrl} />
        </div>
      ) : null}
      {tunnelsEnabled && isService && isRunning && script.port ? (
        <div className="mt-1 px-3">
          <ScriptTunnelSection
            scriptName={name}
            tunnel={script.tunnel ?? null}
            panel={tunnelPanel}
            onOpenMenu={onOpenTunnelMenu}
            onOpen={onOpenTunnel}
            onClose={onCloseTunnel}
            onCopy={onCopyTunnelUrl}
            onRetry={onRetryTunnelProviders}
          />
        </div>
      ) : null}
    </div>
  );
}

function computeTriggerSize(size: "default" | "sm", compact: boolean) {
  if (size === "sm") return compact ? "icon-sm" : "sm";
  return compact ? "icon" : "default";
}

interface WorkspaceScriptsInput {
  serverId: string;
  workspaceId: string;
  scripts: WorkspaceDescriptor["scripts"];
  liveTerminalIds?: readonly string[];
  onScriptTerminalStarted?: (terminalId: string) => void;
  onViewTerminal?: (terminalId: string) => void;
}

export type WorkspaceScriptControls = ReturnType<typeof useWorkspaceScriptsContent>;

export function useWorkspaceScriptsContent({
  serverId,
  workspaceId,
  scripts,
  liveTerminalIds = [],
  onScriptTerminalStarted,
  onViewTerminal,
}: WorkspaceScriptsInput) {
  const { t } = useTranslation();
  const toast = useToast();
  const connection = useSessionStore((state) => state.sessions[serverId]?.connection ?? null);
  const workspaceScriptTunnelsSupported = useSessionStore(
    (state) => state.sessions[serverId]?.serverInfo?.features?.workspaceScriptTunnels === true,
  );
  const tunnelProvidersSupported = useSessionStore(
    (state) => state.sessions[serverId]?.serverInfo?.features?.tunnelProviders === true,
  );
  const tunnelsEnabled = workspaceScriptTunnelsSupported && tunnelProvidersSupported;
  const activeConnection = useHostRuntimeSnapshot(serverId)?.activeConnection ?? null;
  const liveTerminalIdSet = useMemo(() => new Set(liveTerminalIds), [liveTerminalIds]);
  const pendingRestartRef = useRef<Set<string>>(new Set());

  const startScriptMutation = useMutation({
    mutationFn: async (scriptName: string) => {
      if (!connection) throw new Error(t("common.errors.daemonConnectionUnavailable"));
      const result = await connection.workspaceGit.startWorkspaceScript(workspaceId, scriptName);
      if (result.error) throw new Error(result.error);
      return result;
    },
    onError: (error, scriptName) => {
      toast.show(
        error instanceof Error
          ? error.message
          : t("workspace.scripts.states.startFailed", { scriptName }),
        { variant: "error" },
      );
    },
    onSuccess: (result) => {
      if (result.terminalId) onScriptTerminalStarted?.(result.terminalId);
    },
  });
  const startScript = startScriptMutation.mutate;

  const stopScriptMutation = useMutation({
    mutationFn: async (scriptName: string) => {
      if (!connection) throw new Error(t("common.errors.daemonConnectionUnavailable"));
      const terminalId = scripts.find((s) => s.scriptName === scriptName)?.terminalId;
      if (!terminalId) throw new Error(t("workspace.scripts.states.stopFailed", { scriptName }));
      const result = await connection.terminal.killTerminal(terminalId);
      if (!result.success)
        throw new Error(t("workspace.scripts.states.stopFailed", { scriptName }));
    },
    onError: (error, scriptName) => {
      pendingRestartRef.current.delete(scriptName);
      toast.show(
        error instanceof Error
          ? error.message
          : t("workspace.scripts.states.stopFailed", { scriptName }),
        { variant: "error" },
      );
    },
  });

  // Restart = kill the script terminal, then start again once the daemon reports the script as
  // stopped (it tears the runtime entry down on exit).
  useEffect(() => {
    const pending = pendingRestartRef.current;
    if (pending.size === 0) return;
    for (const script of scripts) {
      if (!pending.has(script.scriptName) || script.lifecycle === "running") continue;
      pending.delete(script.scriptName);
      startScript(script.scriptName);
    }
  }, [scripts, startScript]);

  const handleStartScript = useCallback(
    (scriptName: string) => startScriptMutation.mutate(scriptName),
    [startScriptMutation],
  );
  const handleStopScript = useCallback(
    (scriptName: string) => stopScriptMutation.mutate(scriptName),
    [stopScriptMutation],
  );
  const handleRestartScript = useCallback(
    (scriptName: string) => {
      pendingRestartRef.current.add(scriptName);
      stopScriptMutation.mutate(scriptName);
    },
    [stopScriptMutation],
  );
  const handleCopyUrl = useCallback(
    (url: string, label: string) => {
      void Clipboard.writeText(url);
      toast.copied(label);
    },
    [toast],
  );

  const [tunnelPanels, setTunnelPanels] = useState<Record<string, TunnelPanelState>>({});
  const updateTunnelPanel = useCallback((scriptName: string, patch: Partial<TunnelPanelState>) => {
    setTunnelPanels((current) => {
      const previous = current[scriptName] ?? EMPTY_TUNNEL_PANEL;
      return { ...current, [scriptName]: { ...previous, ...patch } };
    });
  }, []);
  const loadTunnelProviders = useCallback(
    async (scriptName: string) => {
      if (!connection) {
        updateTunnelPanel(scriptName, {
          loading: false,
          error: t("common.errors.daemonConnectionUnavailable"),
          providers: null,
        });
        return;
      }
      updateTunnelPanel(scriptName, { loading: true, error: null });
      try {
        const result = await connection.host.listTunnelProviders();
        updateTunnelPanel(scriptName, {
          loading: false,
          providers: result.providers,
        });
      } catch (error: unknown) {
        updateTunnelPanel(scriptName, {
          loading: false,
          error: errorMessageOf(error),
        });
      }
    },
    [connection, t, updateTunnelPanel],
  );
  const handleOpenTunnelMenu = useCallback(
    (scriptName: string) => {
      const current = tunnelPanels[scriptName] ?? EMPTY_TUNNEL_PANEL;
      if (current.menuOpen) {
        updateTunnelPanel(scriptName, { menuOpen: false });
        return;
      }
      updateTunnelPanel(scriptName, { menuOpen: true, error: null });
      void loadTunnelProviders(scriptName);
    },
    [loadTunnelProviders, tunnelPanels, updateTunnelPanel],
  );
  const handleRetryTunnelProviders = useCallback(
    (scriptName: string) => {
      void loadTunnelProviders(scriptName);
    },
    [loadTunnelProviders],
  );
  const handleOpenTunnel = useCallback(
    (scriptName: string, providerId: string) => {
      if (!connection) return;
      updateTunnelPanel(scriptName, { pending: true, error: null });
      const open = async () => {
        try {
          const result = await connection.workspaceGit.openWorkspaceScriptTunnel(
            workspaceId,
            scriptName,
            providerId,
          );
          if (result.error) throw new Error(result.error);
          updateTunnelPanel(scriptName, { pending: false, menuOpen: false });
        } catch (error: unknown) {
          updateTunnelPanel(scriptName, { pending: false, error: errorMessageOf(error) });
        }
      };
      void open();
    },
    [connection, updateTunnelPanel, workspaceId],
  );
  const handleCloseTunnel = useCallback(
    (scriptName: string) => {
      if (!connection) return;
      updateTunnelPanel(scriptName, { pending: true, error: null });
      const close = async () => {
        try {
          const result = await connection.workspaceGit.closeWorkspaceScriptTunnel(
            workspaceId,
            scriptName,
          );
          if (result.error) throw new Error(result.error);
          updateTunnelPanel(scriptName, { pending: false });
        } catch (error: unknown) {
          updateTunnelPanel(scriptName, { pending: false, error: errorMessageOf(error) });
        }
      };
      void close();
    },
    [connection, updateTunnelPanel, workspaceId],
  );
  const handleCopyTunnelUrl = useCallback(
    (_scriptName: string, url: string) => {
      void Clipboard.writeText(url);
      toast.copied();
    },
    [toast],
  );

  const renderContent = useCallback(
    (closePanel: () => void) => (
      <ClosePanelContext value={closePanel}>
        {scripts.map((script) => (
          <ScriptRow
            key={script.scriptName}
            script={script}
            liveTerminalIdSet={liveTerminalIdSet}
            activeConnection={activeConnection}
            isStartPending={startScriptMutation.isPending}
            isStopPending={stopScriptMutation.isPending}
            onStartScript={handleStartScript}
            onStopScript={handleStopScript}
            onRestartScript={handleRestartScript}
            onCopyUrl={handleCopyUrl}
            onViewTerminal={onViewTerminal}
            tunnelsEnabled={tunnelsEnabled}
            tunnelPanel={tunnelPanels[script.scriptName] ?? EMPTY_TUNNEL_PANEL}
            onOpenTunnelMenu={handleOpenTunnelMenu}
            onOpenTunnel={handleOpenTunnel}
            onCloseTunnel={handleCloseTunnel}
            onCopyTunnelUrl={handleCopyTunnelUrl}
            onRetryTunnelProviders={handleRetryTunnelProviders}
          />
        ))}
      </ClosePanelContext>
    ),
    [
      scripts,
      liveTerminalIdSet,
      activeConnection,
      startScriptMutation.isPending,
      stopScriptMutation.isPending,
      handleStartScript,
      handleStopScript,
      handleRestartScript,
      handleCopyUrl,
      onViewTerminal,
      tunnelsEnabled,
      tunnelPanels,
      handleOpenTunnelMenu,
      handleOpenTunnel,
      handleCloseTunnel,
      handleCopyTunnelUrl,
      handleRetryTunnelProviders,
    ],
  );
  const hasScripts = scripts.length > 0;
  const hasAnyRunning = scripts.some((script) => script.lifecycle === "running");
  return useMemo(
    () => ({ renderContent, hasAnyRunning, hasScripts }),
    [renderContent, hasAnyRunning, hasScripts],
  );
}

export function WorkspaceScriptsButton({
  controls,
  hideLabels,
  size = "default",
  ghost: ghostProp = false,
  presentation = "split",
}: WorkspaceScriptsButtonProps): ReactElement | null {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const closePanel = useCallback(() => setOpen(false), []);
  const handleOpenChange = useCallback((nextOpen: boolean) => setOpen(nextOpen), []);
  const { renderContent, hasAnyRunning, hasScripts } = controls;
  if (!hasScripts) return null;
  const content = renderContent(closePanel);
  const ghost = presentation === "ghost" || ghostProp;
  const triggerSize = computeTriggerSize(size, ghost || hideLabels === true);

  return (
    <div className="flex shrink-0 items-center gap-1">
      <Popover open={open} onOpenChange={handleOpenChange}>
        <PopoverTrigger asChild>
          {/* `size` shrinks the trigger in the workspace's 36px header. */}
          <Button
            variant={ghost ? "ghost" : "outline"}
            size={triggerSize}
            data-testid="workspace-scripts-button"
            aria-label={t("workspace.scripts.accessibility.trigger")}
          >
            <Play className={hasAnyRunning ? "text-blue-500" : undefined} />
            {hideLabels || ghost ? null : t("workspace.scripts.title")}
            {ghost || hideLabels ? null : <ChevronDown data-icon="inline-end" />}
          </Button>
        </PopoverTrigger>
        <PopoverContent
          align="end"
          sideOffset={4}
          className="w-auto max-w-[280px] min-w-[200px] gap-0 p-1"
          data-testid="workspace-scripts-menu"
        >
          {content}
        </PopoverContent>
      </Popover>
    </div>
  );
}
