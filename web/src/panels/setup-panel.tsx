// Port of archive/expo-app:packages/app/src/panels/setup-panel.tsx: the worktree setup log — one collapsible
// row per setup command, the running one open, its output below. Same logic; the view is DOM.
// Converted from the Expo file by archive/expo-app:web/scripts/port/setup-panel.py; edit it directly.
import { CodeBlock, CodeBlockContent } from "@/ui/code-block";
import { Card } from "@/ui/card";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/ui/collapsible";
import { Spinner } from "@/ui/spinner";
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/ui/alert";
import { Button } from "@/ui/button";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  CheckCircle2,
  ChevronRight,
  CircleAlert,
  SquareTerminal,
  TriangleAlert,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import invariant from "tiny-invariant";
import { usePaneContext } from "@/panels/pane-context";
import { definePanel, type PanelDescriptor } from "@/panels/panel-registry";
import { buildWorkspaceTabPersistenceKey, type WorkspaceTabTarget } from "@/workspace-tabs/model";
import { cn } from "cn";
import {
  useWorkspaceSetupStore,
  type WorkspaceSetupSnapshot,
} from "@/stores/workspace-setup-store";
import { useHostRuntimeConnection } from "@/runtime/host-runtime";
import { processCarriageReturns } from "@/panels/setup-log";

function useSetupPanelDescriptor(
  target: WorkspaceTabTarget,
  context: { serverId: string; workspaceId: string },
): PanelDescriptor {
  if (target.kind !== "setup") {
    throw new Error(`Setup panel descriptor requires setup target, got ${target.kind}`);
  }
  const { t } = useTranslation();
  const key = buildWorkspaceTabPersistenceKey({
    serverId: context.serverId,
    workspaceId: target.workspaceId,
  });
  const snapshot = useWorkspaceSetupStore((state) => (key ? (state.snapshots[key] ?? null) : null));

  if (snapshot?.status === "completed") {
    return {
      label: t("workspace.setup.descriptor.label"),
      subtitle: t("workspace.setup.descriptor.completed"),
      tooltip: t("workspace.setup.descriptor.completed"),
      titleState: "ready",
      icon: CheckCircle2,
      statusBucket: null,
    };
  }

  if (snapshot?.status === "failed") {
    return {
      label: t("workspace.setup.descriptor.label"),
      subtitle: t("workspace.setup.descriptor.failed"),
      tooltip: t("workspace.setup.descriptor.failed"),
      titleState: "ready",
      icon: CircleAlert,
      statusBucket: null,
    };
  }

  if (snapshot?.status === "blocked") {
    return {
      label: t("workspace.setup.descriptor.label"),
      subtitle: t("workspace.setup.descriptor.blocked"),
      tooltip: t("workspace.setup.descriptor.blocked"),
      titleState: "ready",
      icon: CircleAlert,
      statusBucket: null,
    };
  }

  return {
    label: t("workspace.setup.descriptor.label"),
    subtitle: t("workspace.setup.descriptor.workspace"),
    tooltip: t("workspace.setup.descriptor.workspace"),
    titleState: "ready",
    icon: SquareTerminal,
    statusBucket: snapshot?.status === "running" ? "running" : null,
  };
}

type CommandStatus = "running" | "completed" | "failed";

function CommandStatusIcon({ status }: { status: CommandStatus }) {
  if (status === "running") {
    return <Spinner className="size-3.5 text-foreground" />;
  }
  if (status === "completed") {
    return <CheckCircle2 size={14} className="text-green-500" />;
  }
  return <CircleAlert size={14} className="text-red-500" />;
}

function formatDuration(ms: number): string {
  if (ms < 1000) return `${ms}ms`;
  const seconds = Math.floor(ms / 1000);
  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.floor(seconds / 60);
  const remainingSeconds = seconds % 60;
  return `${minutes}m ${remainingSeconds}s`;
}

type SetupCommand = WorkspaceSetupSnapshot["detail"]["commands"][number];

const EMPTY_COMMANDS: SetupCommand[] = [];

interface SetupActionProps {
  serverId: string;
  workspaceId: string;
  source?: WorkspaceSetupSnapshot["blockedSource"];
}

type SetupActionState = { status: "idle" | "pending" } | { status: "failed"; message: string };

function SetupAction({ serverId, workspaceId, source }: SetupActionProps) {
  const { t } = useTranslation();
  const connection = useHostRuntimeConnection(serverId)?.workspaceGit ?? null;
  const [state, setState] = useState<SetupActionState>({ status: "idle" });
  const isRunningSetup = state.status === "pending";
  const runSetup = useCallback(async () => {
    if (!connection) return;
    setState({ status: "pending" });
    try {
      const response = await connection.runWorkspaceSetup(workspaceId, source);
      if (response.error || !response.started)
        throw new Error(response.error || t("workspace.setup.blocked.runFailed"));
      setState({ status: "idle" });
    } catch (error) {
      const message =
        error instanceof Error ? error.message : t("workspace.setup.blocked.runFailed");
      setState({ status: "failed", message });
    }
  }, [connection, source, t, workspaceId]);

  const action = (
    <Button
      variant="secondary"
      onClick={runSetup}
      size="sm"
      disabled={!connection || isRunningSetup}
    >
      {isRunningSetup ? <Spinner data-icon="inline-start" /> : null}
      {source ? t("workspace.setup.blocked.run") : t("common.actions.retry")}
    </Button>
  );
  return (
    <>
      {source ? (
        <Alert data-testid="workspace-setup-blocked">
          <TriangleAlert />
          <AlertTitle>{t("workspace.setup.blocked.title")}</AlertTitle>
          <AlertDescription>
            {t("workspace.setup.blocked.description", {
              repository: source.headRepository,
            })}
          </AlertDescription>
          <AlertAction>{action}</AlertAction>
        </Alert>
      ) : (
        <div>{action}</div>
      )}
      {state.status === "failed" ? (
        <Alert variant="destructive">
          <CircleAlert />
          <AlertDescription>{state.message}</AlertDescription>
        </Alert>
      ) : null}
    </>
  );
}

function resolveAutoExpandIndex(commands: { index: number; status: string }[]): number | null {
  const running = commands.find((c) => c.status === "running");
  if (running) return running.index;
  if (commands.length > 0) return commands[commands.length - 1].index;
  return null;
}

function resolveSetupStatusLabel(
  status: string | undefined,
  labels: Record<CommandStatus | "blocked" | "waiting", string>,
): string {
  if (status === "running") return labels.running;
  if (status === "completed") return labels.completed;
  if (status === "failed") return labels.failed;
  if (status === "blocked") return labels.blocked;
  return labels.waiting;
}

function resolveCommandLog(
  command: SetupCommand,
  autoExpandIndex: number | null,
  log: string,
): string {
  if ("log" in command && typeof command.log === "string") {
    return command.log;
  }
  if (command.index === autoExpandIndex) return log;
  return "";
}

interface BuildCommandRowPropsArgs {
  command: SetupCommand;
  autoExpandIndex: number | null;
  log: string;
  expandedIndices: Set<number>;
  manuallyCollapsed: Set<number>;
  snapshotError: string | null | undefined;
}

function buildCommandRowState(args: BuildCommandRowPropsArgs) {
  const { command, autoExpandIndex, log, expandedIndices, manuallyCollapsed, snapshotError } = args;
  const isExpanded = expandedIndices.has(command.index);
  const hasError = command.status === "failed" && Boolean(snapshotError);
  const commandLog = resolveCommandLog(command, autoExpandIndex, log);
  const hasLog = commandLog.trim().length > 0;
  const isExpandable = command.status !== "running" || hasLog || hasError;
  const isAutoExpanded = command.index === autoExpandIndex && !manuallyCollapsed.has(command.index);
  const showDetail = isExpanded || isAutoExpanded;
  const processedLog = hasLog ? processCarriageReturns(commandLog) : "";
  return { hasError, hasLog, isExpandable, isAutoExpanded, showDetail, processedLog };
}

function useWorkspaceSetupSnapshot(serverId: string, workspaceId: string) {
  const connection = useHostRuntimeConnection(serverId)?.workspaceGit ?? null;
  const key = buildWorkspaceTabPersistenceKey({ serverId, workspaceId });
  const snapshot = useWorkspaceSetupStore((state) => (key ? (state.snapshots[key] ?? null) : null));
  const upsertProgress = useWorkspaceSetupStore((state) => state.upsertProgress);
  const requestedRef = useRef(false);

  useEffect(() => {
    if (snapshot || requestedRef.current || !connection) return;
    requestedRef.current = true;
    connection
      .fetchWorkspaceSetupStatus(workspaceId)
      .then((response) => {
        if (response.snapshot) {
          upsertProgress({
            serverId,
            payload: { workspaceId: response.workspaceId, ...response.snapshot },
          });
        }
        return;
      })
      .catch(() => {
        // Server may not support this yet — ignore.
      });
  }, [connection, snapshot, serverId, upsertProgress, workspaceId]);

  return snapshot;
}

function useExpandedSetupCommands() {
  const [expandedIndices, setExpandedIndices] = useState<Set<number>>(new Set());
  const [manuallyCollapsed, setManuallyCollapsed] = useState<Set<number>>(new Set());
  const toggleExpanded = useCallback((index: number, isAutoExpanded: boolean) => {
    setExpandedIndices((prev) => {
      const next = new Set(prev);
      if (next.has(index) || isAutoExpanded) {
        next.delete(index);
        if (isAutoExpanded) setManuallyCollapsed((current) => new Set(current).add(index));
      } else {
        next.add(index);
        setManuallyCollapsed((current) => {
          const updated = new Set(current);
          updated.delete(index);
          return updated;
        });
      }
      return next;
    });
  }, []);
  return { expandedIndices, manuallyCollapsed, toggleExpanded };
}

function SetupPanel() {
  const { t } = useTranslation();
  const { serverId, target } = usePaneContext();
  invariant(target.kind === "setup", "SetupPanel requires setup target");

  const snapshot = useWorkspaceSetupSnapshot(serverId, target.workspaceId);

  const commands = snapshot?.detail.commands ?? EMPTY_COMMANDS;
  const log = snapshot?.detail.log ?? "";
  const hasNoSetupCommands =
    snapshot?.status === "completed" && commands.length === 0 && log.trim().length === 0;
  const isWaiting = !snapshot || (snapshot.status === "running" && commands.length === 0);

  const { expandedIndices, manuallyCollapsed, toggleExpanded } = useExpandedSetupCommands();

  const autoExpandIndex = resolveAutoExpandIndex(commands);
  const statusLabels = useMemo(
    () => ({
      running: t("workspace.setup.status.running"),
      completed: t("workspace.setup.status.completed"),
      failed: t("workspace.setup.status.failed"),
      blocked: t("workspace.setup.status.blocked"),
      waiting: t("workspace.setup.status.waiting"),
    }),
    [t],
  );
  const statusLabel = resolveSetupStatusLabel(snapshot?.status, statusLabels);

  return (
    <div
      className="flex min-h-0 flex-1 flex-col overflow-y-auto bg-background p-4"
      data-testid="workspace-setup-panel"
    >
      {/* Hidden element for status — preserves testID for E2E */}
      <span className="sr-only" data-testid="workspace-setup-status">
        {statusLabel}
      </span>
      <SetupPanelBody
        serverId={serverId}
        workspaceId={target.workspaceId}
        snapshot={snapshot}
        commands={commands}
        log={log}
        isWaiting={isWaiting}
        hasNoSetupCommands={hasNoSetupCommands}
        autoExpandIndex={autoExpandIndex}
        expandedIndices={expandedIndices}
        manuallyCollapsed={manuallyCollapsed}
        onToggle={toggleExpanded}
      />
    </div>
  );
}

interface SetupPanelBodyProps {
  serverId: string;
  workspaceId: string;
  snapshot: WorkspaceSetupSnapshot | null;
  commands: SetupCommand[];
  log: string;
  isWaiting: boolean;
  hasNoSetupCommands: boolean;
  autoExpandIndex: number | null;
  expandedIndices: Set<number>;
  manuallyCollapsed: Set<number>;
  onToggle: (index: number, isAutoExpanded: boolean) => void;
}

function SetupPanelBody(props: SetupPanelBodyProps) {
  const { t } = useTranslation();
  const { snapshot, commands, log } = props;
  if (snapshot?.status === "blocked" && snapshot.blockedSource) {
    return (
      <SetupAction
        serverId={props.serverId}
        workspaceId={props.workspaceId}
        source={snapshot.blockedSource}
      />
    );
  }
  if (props.isWaiting) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center gap-3">
        <Spinner className="size-8 text-muted-foreground" />
        <span className="text-sm text-muted-foreground">{t("workspace.setup.waiting")}</span>
      </div>
    );
  }
  if (props.hasNoSetupCommands) {
    return (
      <div className="flex flex-1 items-center justify-center">
        <span
          className="text-sm text-muted-foreground"
          aria-label={t("workspace.setup.accessibility.noCommands")}
        >
          {t("workspace.setup.empty.noCommands")}
        </span>
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-2">
      {commands.map((command) => {
        const rowState = buildCommandRowState({
          command,
          autoExpandIndex: props.autoExpandIndex,
          log,
          expandedIndices: props.expandedIndices,
          manuallyCollapsed: props.manuallyCollapsed,
          snapshotError: snapshot?.error,
        });
        return (
          <SetupCommandRow
            key={`${command.index}:${command.command}`}
            command={command}
            {...rowState}
            errorMessage={snapshot?.error ?? null}
            onToggle={props.onToggle}
          />
        );
      })}
      <StandaloneLogView commands={commands} log={log} />
      <TopLevelSetupError snapshotError={snapshot?.error ?? null} commands={commands} />
      {snapshot?.status === "failed" && commands.length > 0 ? (
        <SetupAction serverId={props.serverId} workspaceId={props.workspaceId} />
      ) : null}
    </div>
  );
}

interface SetupCommandRowProps {
  command: SetupCommand;
  showDetail: boolean;
  isAutoExpanded: boolean;
  isExpandable: boolean;
  hasLog: boolean;
  hasError: boolean;
  processedLog: string;
  errorMessage: string | null;
  onToggle: (index: number, isAutoExpanded: boolean) => void;
}

function SetupCommandRow({
  command,
  showDetail,
  isAutoExpanded,
  isExpandable,
  hasLog,
  hasError,
  processedLog,
  errorMessage,
  onToggle,
}: SetupCommandRowProps) {
  const { t } = useTranslation();
  const handlePress = useCallback(() => {
    if (!isExpandable) return;
    onToggle(command.index, isAutoExpanded);
  }, [command.index, isAutoExpanded, isExpandable, onToggle]);

  return (
    <Collapsible open={showDetail} onOpenChange={handlePress} disabled={!isExpandable} asChild>
      <Card size="sm" className="gap-0 py-0">
        <CollapsibleTrigger
          className={cn(
            "flex w-full items-center gap-2 px-3 py-2 text-left",
            showDetail && "border-b",
            !isExpandable && "cursor-default",
          )}
        >
          <span className="flex size-[18px] shrink-0 items-center justify-center">
            <CommandStatusIcon status={command.status} />
          </span>
          <span className="min-w-0 flex-1 truncate text-sm text-foreground">{command.command}</span>
          {command.status === "failed" && command.exitCode != null ? (
            <span className="shrink-0 text-xs text-destructive">
              {t("workspace.scripts.states.exitCode", { code: command.exitCode })}
            </span>
          ) : null}
          {command.durationMs != null ? (
            <span className="shrink-0 text-xs text-muted-foreground">
              {formatDuration(command.durationMs)}
            </span>
          ) : null}
          <SetupCommandChevron showDetail={showDetail} />
        </CollapsibleTrigger>
        <CollapsibleContent>
          {hasLog ? (
            <CodeBlock className="rounded-none border-0">
              <CodeBlockContent
                className="max-h-[400px]"
                data-testid="workspace-setup-log"
                aria-label={t("workspace.setup.accessibility.log")}
              >
                {processedLog}
              </CodeBlockContent>
            </CodeBlock>
          ) : (
            <div
              className="p-3"
              data-testid="workspace-setup-log"
              aria-label={t("workspace.setup.accessibility.log")}
            >
              <span className="text-sm text-muted-foreground italic">
                {t("workspace.setup.log.noOutput")}
              </span>
            </div>
          )}
          {hasError && errorMessage ? (
            <Alert variant="destructive" className="rounded-none border-0 whitespace-pre-wrap">
              <AlertDescription className="select-text">{errorMessage}</AlertDescription>
            </Alert>
          ) : null}
        </CollapsibleContent>
      </Card>
    </Collapsible>
  );
}

export const setupPanelRegistration = definePanel("setup", {
  component: SetupPanel,
  useDescriptor: useSetupPanelDescriptor,
});

function SetupCommandChevron({ showDetail }: { showDetail: boolean }) {
  return (
    <ChevronRight
      size={14}
      className={cn("shrink-0 text-muted-foreground", showDetail && "rotate-90")}
    />
  );
}

function StandaloneLogView({ commands, log }: { commands: SetupCommand[]; log: string }) {
  const { t } = useTranslation();
  if (commands.length !== 0 || log.trim().length === 0) return null;
  return (
    <div
      className="max-h-[400px] overflow-y-auto p-3"
      data-testid="workspace-setup-log"
      aria-label={t("workspace.setup.accessibility.log")}
    >
      <pre className="font-mono text-[13px] leading-5 whitespace-pre-wrap break-words text-foreground select-text">
        {log}
      </pre>
    </div>
  );
}

function TopLevelSetupError({
  snapshotError,
  commands,
}: {
  snapshotError: string | null;
  commands: SetupCommand[];
}) {
  if (!snapshotError) return null;
  if (commands.some((c) => c.status === "failed")) return null;
  return (
    <div className="bg-red-100 p-3 text-sm whitespace-pre-wrap text-red-800 select-text dark:bg-red-950 dark:text-red-200">
      {snapshotError}
    </div>
  );
}
