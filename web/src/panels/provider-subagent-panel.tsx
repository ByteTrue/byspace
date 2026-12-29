// Port of archive/expo-app:packages/app/src/panels/provider-subagent-panel.tsx: same logic, DOM view.
// Converted from the Expo file by archive/expo-app:web/scripts/port/provider-subagent-panel.py; edit it directly.
import { useCallback, useEffect, useMemo, useState } from "react";
import invariant from "tiny-invariant";
import { useShallow } from "zustand/react/shallow";
import { AgentStreamView } from "@/agent-stream/view";
import { getProviderIcon } from "@/widgets/provider-icons";
import {
  resolveComposerTrackControlClearance,
  resolveComposerTrackTailClearance,
} from "@/composer/pill-styles";
import { ComposerTrackBar } from "@/composer/tracks";
import { useIsCompactFormFactor } from "@/constants/layout";
import type { AgentScreenAgent } from "@/hooks/use-agent-screen-state-machine";
import { usePaneContext } from "@/panels/pane-context";
import { definePanel, type PanelDescriptor } from "@/panels/panel-registry";
import { useSessionStore } from "@/stores/session-store";
import type { ProviderSubagentTimelinePayload } from "@/daemon/daemon-connection";
import { useSubagentsForParent } from "@/subagents/select";
import { SubagentsTrack } from "@/subagents/track";
import {
  providerSubagentKey,
  providerSubagentLifecycleStatus,
  refreshProviderSubagents,
  useProviderSubagentStore,
} from "@/subagents/provider-store";
import type { PendingPermission } from "@/types/shared";
import type { StreamItem } from "@/types/stream";
import { deriveSidebarStateBucket } from "@/sidebar/agent-state";
import { TIMELINE_FETCH_PAGE_SIZE } from "@/timeline/timeline-fetch-policy";
import type { TurnPresentation } from "@/timeline/turn-liveness";
import type { WorkspaceTabTarget } from "@/workspace-tabs/model";

const EMPTY_PERMISSIONS = new Map<string, PendingPermission>();
const EMPTY_STREAM_ITEMS: StreamItem[] = [];
const NOOP_SUBAGENT = () => undefined;

function resolveChildTrackClearance(childCount: number, isCompact: boolean) {
  if (childCount === 0) return { tail: 0, controls: 0 };
  return {
    tail: resolveComposerTrackTailClearance(isCompact),
    controls: resolveComposerTrackControlClearance(isCompact),
  };
}

function ProviderSubagentChildTrack({
  serverId,
  rows,
  onOpenProviderSubagent,
}: {
  serverId: string;
  rows: ReturnType<typeof useSubagentsForParent>;
  onOpenProviderSubagent: (parentAgentId: string, subagentId: string) => void;
}) {
  if (rows.length === 0) return null;
  return (
    <ComposerTrackBar>
      <SubagentsTrack
        serverId={serverId}
        rows={rows}
        onOpenSubagent={NOOP_SUBAGENT}
        onOpenProviderSubagent={onOpenProviderSubagent}
        onArchiveSubagent={NOOP_SUBAGENT}
      />
    </ComposerTrackBar>
  );
}

function formatProviderLabel(provider: string): string {
  return provider
    .split(/[-_\s]+/)
    .filter(Boolean)
    .map((part) => part.charAt(0).toUpperCase() + part.slice(1))
    .join(" ");
}

function useProviderSubagentDescriptor(
  target: WorkspaceTabTarget,
  context: { serverId: string },
): PanelDescriptor {
  if (target.kind !== "provider_subagent") {
    throw new Error(
      `Provider subagent panel descriptor requires provider_subagent target, got ${target.kind}`,
    );
  }
  const descriptor = useProviderSubagentStore((state) =>
    state.descriptors.get(
      providerSubagentKey(context.serverId, target.parentAgentId, target.subagentId),
    ),
  );
  const parentProvider = useSessionStore(
    (state) => state.sessions[context.serverId]?.agents.get(target.parentAgentId)?.provider,
  );
  const provider = descriptor?.provider ?? parentProvider ?? "agent";
  // The task names the tab; the subagent type is supporting detail beside the provider.
  const subagentType = descriptor?.title?.trim();
  const label = descriptor?.description?.trim() || subagentType || "Subagent";
  const providerLabel = `${formatProviderLabel(provider)} subagent`;
  return {
    label,
    subtitle:
      subagentType && subagentType !== label ? `${subagentType} · ${providerLabel}` : providerLabel,
    tooltip: label,
    titleState: descriptor ? "ready" : "loading",
    icon: getProviderIcon(provider, context.serverId),
    statusBucket: descriptor
      ? deriveSidebarStateBucket({
          status: providerSubagentLifecycleStatus(descriptor.status),
          requiresAttention: descriptor.status === "failed",
        })
      : null,
  };
}

function ProviderSubagentPanel() {
  const { serverId, target, openFileInWorkspace, openTab } = usePaneContext();
  invariant(target.kind === "provider_subagent", "ProviderSubagentPanel requires provider target");
  const key = providerSubagentKey(serverId, target.parentAgentId, target.subagentId);
  const streamId = `provider:${encodeURIComponent(target.parentAgentId)}:${encodeURIComponent(target.subagentId)}`;
  const { descriptor, timeline } = useProviderSubagentStore(
    useShallow((state) => ({
      descriptor: state.descriptors.get(key) ?? null,
      timeline: state.timelines.get(key) ?? null,
    })),
  );
  const parent = useSessionStore(
    (state) =>
      state.sessions[serverId]?.agents.get(target.parentAgentId) ??
      state.sessions[serverId]?.agentDetails.get(target.parentAgentId) ??
      null,
  );
  const connection = useSessionStore((state) => {
    const session = state.sessions[serverId];
    return session?.serverInfo?.permissions?.includes("workspace.read")
      ? (session.connection?.agent ?? null)
      : null;
  });
  const revision = useSessionStore((state) => state.sessions[serverId]?.promptAccessRevision);
  const acceptTimeline = useCallback(
    (payload: ProviderSubagentTimelinePayload) => {
      const session = useSessionStore.getState().sessions[serverId];
      if (
        !connection ||
        session?.connection?.agent !== connection ||
        session.promptAccessRevision !== revision
      )
        return;
      useProviderSubagentStore.getState().replaceTimeline(serverId, payload);
    },
    [connection, revision, serverId],
  );
  const [isLoadingOlder, setIsLoadingOlder] = useState(false);
  const isCompact = useIsCompactFormFactor();
  const childRows = useSubagentsForParent({
    serverId,
    parentAgentId: target.parentAgentId,
    providerParentSubagentId: target.subagentId,
  });
  const childTrackClearance = resolveChildTrackClearance(childRows.length, isCompact);
  const openProviderChild = useCallback(
    (parentAgentId: string, subagentId: string) => {
      openTab({ kind: "provider_subagent", parentAgentId, subagentId });
    },
    [openTab],
  );

  useEffect(() => {
    if (!connection) return;
    void refreshProviderSubagents(connection, serverId, target.parentAgentId).catch(
      () => undefined,
    );
  }, [connection, serverId, target.parentAgentId]);

  const descriptorUpdatedAt = descriptor?.updatedAt;
  useEffect(() => {
    if (!connection) return;
    void connection
      .fetchProviderSubagentTimeline(target.parentAgentId, target.subagentId, {
        direction: "tail",
        limit: TIMELINE_FETCH_PAGE_SIZE,
      })
      .then(acceptTimeline)
      .catch(() => undefined);
  }, [acceptTimeline, connection, descriptorUpdatedAt, target.parentAgentId, target.subagentId]);

  const loadOlder = useCallback((): boolean => {
    if (!connection || isLoadingOlder || !timeline?.hasOlder || !timeline.epoch) {
      return false;
    }
    const firstSeq = timeline.rows.size ? Math.min(...timeline.rows.keys()) : null;
    if (firstSeq === null) return false;
    setIsLoadingOlder(true);
    void connection
      .fetchProviderSubagentTimeline(target.parentAgentId, target.subagentId, {
        direction: "before",
        cursor: { epoch: timeline.epoch, seq: firstSeq },
        limit: TIMELINE_FETCH_PAGE_SIZE,
      })
      .then(acceptTimeline)
      .catch(() => undefined)
      .finally(() => setIsLoadingOlder(false));
    return true;
  }, [
    acceptTimeline,
    connection,
    isLoadingOlder,
    target.parentAgentId,
    target.subagentId,
    timeline,
  ]);
  const firstTimelineSeq = timeline?.rows.size ? Math.min(...timeline.rows.keys()) : null;
  const progressKey =
    timeline?.epoch && firstTimelineSeq !== null ? `${timeline.epoch}:${firstTimelineSeq}` : null;
  const subtitle = descriptor?.subtitle?.trim();

  const streamContext = useMemo<AgentScreenAgent>(
    () => ({
      serverId,
      id: streamId,
      provider: descriptor?.provider ?? parent?.provider,
      status: descriptor ? providerSubagentLifecycleStatus(descriptor.status) : "initializing",
      cwd: descriptor?.cwd ?? parent?.cwd ?? "",
      workspaceId: parent?.workspaceId,
      projectPlacement: parent?.projectPlacement,
    }),
    [descriptor, parent, serverId, streamId],
  );
  const historyPagination = useMemo(
    () => ({
      hasOlder: timeline?.hasOlder === true,
      isLoadingOlder,
      progressKey,
      onLoadOlder: loadOlder,
    }),
    [isLoadingOlder, loadOlder, progressKey, timeline?.hasOlder],
  );
  const turnPresentation = useMemo<TurnPresentation>(
    () => ({
      isActive: descriptor?.status === "running",
      isCancelling: false,
      startedAt: null,
      turnId: null,
    }),
    [descriptor?.status],
  );

  return (
    <div className="relative flex min-h-0 flex-1 flex-col" data-testid="provider-subagent-panel">
      {subtitle ? (
        <div className="border-b px-3 py-1">
          <span
            className="block truncate text-xs text-muted-foreground"
            data-testid="provider-subagent-pane-subtitle"
          >
            {subtitle}
          </span>
        </div>
      ) : null}
      <AgentStreamView
        agentId={streamId}
        serverId={serverId}
        context={streamContext}
        streamItems={timeline?.tail ?? EMPTY_STREAM_ITEMS}
        streamHead={timeline?.head ?? EMPTY_STREAM_ITEMS}
        turnPresentation={turnPresentation}
        pendingPermissions={EMPTY_PERMISSIONS}
        isAuthoritativeHistoryReady
        onOpenWorkspaceFile={openFileInWorkspace}
        readOnly
        historyPagination={historyPagination}
        bottomOverlayTailClearance={childTrackClearance.tail}
        bottomOverlayControlClearance={childTrackClearance.controls}
      />
      <ProviderSubagentChildTrack
        serverId={serverId}
        rows={childRows}
        onOpenProviderSubagent={openProviderChild}
      />
    </div>
  );
}

export const providerSubagentPanelRegistration = definePanel("provider_subagent", {
  component: ProviderSubagentPanel,
  useDescriptor: useProviderSubagentDescriptor,
});
