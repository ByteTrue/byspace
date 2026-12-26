import { useEffect, useLayoutEffect, useRef } from "react";
import { getHostRuntimeStore } from "@/runtime/host-runtime";
import { useSessionStore } from "@/stores/session-store";
import type { WorkspaceLayout } from "@/stores/workspace-layout-store";
import type { WorkspaceTab, WorkspaceTabTarget } from "@/workspace-tabs/model";
import {
  WorkspaceFocusBinding,
  WorkspaceViewedTimelineBinding,
  resolveWorkspaceFocusTarget,
  type ViewedWorkspaceTimeline,
} from "./workspace-presence";

export interface WorkspaceViewedTimelinesInput {
  serverId: string;
  workspaceKey: string | null;
  layout: WorkspaceLayout | null;
  tabs: WorkspaceTab[];
  routeFocused: boolean;
  focusedPaneOnly: boolean;
  previewAgentId: string | null;
}

export function useWorkspaceViewedTimelines(input: WorkspaceViewedTimelinesInput): void {
  const timelineOwner: ViewedWorkspaceTimeline | null = useSessionStore(
    (state) => state.sessions[input.serverId]?.viewedTimelineSync ?? null,
  );
  const bindingRef = useRef<WorkspaceViewedTimelineBinding | null>(null);
  if (!bindingRef.current) {
    bindingRef.current = new WorkspaceViewedTimelineBinding({
      prepareAgentTimeline: (serverId, agentId) => {
        void getHostRuntimeStore()
          .prepareAgentTimeline(serverId, agentId)
          .catch(() => undefined);
      },
    });
  }
  const binding = bindingRef.current;
  const { serverId, workspaceKey, layout, tabs, routeFocused, focusedPaneOnly, previewAgentId } =
    input;

  useLayoutEffect(() => {
    binding.publish({
      serverId,
      workspaceKey,
      layout,
      tabs,
      routeFocused,
      focusedPaneOnly,
      previewAgentId,
      timelineOwner,
    });
  }, [
    binding,
    focusedPaneOnly,
    layout,
    previewAgentId,
    routeFocused,
    serverId,
    tabs,
    timelineOwner,
    workspaceKey,
  ]);

  useEffect(() => {
    binding.prepare({
      serverId,
      workspaceKey,
      layout,
      tabs,
      routeFocused,
      focusedPaneOnly,
      previewAgentId,
      timelineOwner,
    });
  }, [
    binding,
    focusedPaneOnly,
    layout,
    previewAgentId,
    routeFocused,
    serverId,
    tabs,
    timelineOwner,
    workspaceKey,
  ]);

  useEffect(() => () => binding.dispose(), [binding]);
}

export interface WorkspaceFocusSyncInput {
  serverId: string;
  focused: boolean;
  activeTabTarget: WorkspaceTabTarget | null;
  previewAgentId: string | null;
}

export function useWorkspaceFocusSync(input: WorkspaceFocusSyncInput): void {
  const bindingRef = useRef<WorkspaceFocusBinding | null>(null);
  if (!bindingRef.current) {
    bindingRef.current = new WorkspaceFocusBinding({
      setFocusedTarget: (serverId, target) => {
        const store = useSessionStore.getState();
        store.setFocusedAgentId(serverId, target.agentId);
        store.setFocusedTerminalId(serverId, target.terminalId);
      },
    });
  }
  const binding = bindingRef.current;
  const { agentId, terminalId } = resolveWorkspaceFocusTarget({
    previewAgentId: input.previewAgentId,
    activeTabTarget: input.activeTabTarget,
  });

  useEffect(() => {
    binding.update({
      focused: input.focused,
      serverId: input.serverId,
      target: { agentId, terminalId },
    });
  }, [agentId, binding, input.focused, input.serverId, terminalId]);

  useEffect(() => () => binding.dispose(), [binding]);
}
