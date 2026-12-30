import { createContext, useCallback, useContext } from "react";
import { Archive, RotateCcw } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useAgentHistory } from "@/screens/use-agent-history";
import { useWorkspaceLayoutStore, findPaneContainingTab } from "@/stores/workspace-layout-store";
import {
  DropdownMenuItem,
  DropdownMenuSub,
  DropdownMenuSubTrigger,
  DropdownMenuPortal,
  DropdownMenuSubContent,
} from "@/ui/dropdown-menu";

export const RecoveryScope = createContext<{
  serverId: string;
  workspaceId: string;
  workspaceKey: string | null;
  connected: boolean;
}>({ serverId: "", workspaceId: "", workspaceKey: null, connected: false });

export function useRecovery(enabled: boolean) {
  const { serverId, workspaceId, workspaceKey, connected } = useContext(RecoveryScope);
  const entry = useWorkspaceLayoutStore((state) =>
    workspaceKey ? state.closedTabsByWorkspace[workspaceKey]?.[0] : undefined,
  );
  const history = useAgentHistory({
    serverId,
    enabled: enabled && connected && Boolean(workspaceKey),
  });
  const error = !connected || history.isError || history.hostErrors.length > 0;
  const agents = error
    ? []
    : history.agents
        .filter(
          (agent) =>
            agent.serverId === serverId && agent.workspaceId === workspaceId && agent.archivedAt,
        )
        .sort((a, b) => Number(b.archivedAt) - Number(a.archivedAt));
  const canReopen = Boolean(entry && (connected || entry.target.kind !== "agent"));
  function reopen() {
    if (!workspaceKey || !canReopen) return;
    const store = useWorkspaceLayoutStore.getState();
    if (store.closedTabsByWorkspace[workspaceKey]?.[0] === entry)
      store.reopenClosedTab(workspaceKey);
  }
  function open(agentId: string, launcherId?: string) {
    if (!workspaceKey || !agents.some((agent) => agent.id === agentId)) return;
    const store = useWorkspaceLayoutStore.getState();
    const layout = store.layoutByWorkspace[workspaceKey];
    const pane = launcherId && layout ? findPaneContainingTab(layout.root, launcherId) : null;
    const tabId = store.openTab({
      workspaceKey,
      target: { kind: "agent", agentId },
      intent: "reveal",
      pin: true,
      placement: pane ? { mode: "pane", paneId: pane.id } : { mode: "focused" },
    });
    if (
      tabId &&
      launcherId &&
      pane?.tabs?.some((tab) => tab.tabId === launcherId && tab.target.kind === "new_tab")
    )
      store.closeTab(workspaceKey, launcherId);
  }
  return {
    agents,
    open,
    reopen,
    canReopen,
    error,
    available: !error && (agents.length > 0 || history.hasMore),
    hasMore: !error && history.hasMore,
    loadMore: history.loadMore,
    isLoadingMore: history.isLoadingMore,
  };
}

export function RecoveryMenu({ surface }: { surface: "header" | "new-tab-menu" }) {
  const { t } = useTranslation();
  const recovery = useRecovery(true);
  const chooseAgent = (id: string) => () => recovery.open(id);
  const loadMore = useCallback(
    (event: Event) => {
      event.preventDefault();
      recovery.loadMore();
    },
    [recovery],
  );
  return (
    <>
      <DropdownMenuItem
        data-testid={
          surface === "header"
            ? "workspace-header-reopen-closed-tab"
            : "workspace-new-tab-menu-reopen-closed"
        }
        disabled={!recovery.canReopen}
        onSelect={recovery.reopen}
      >
        <RotateCcw />
        {t("workspace.tabs.actions.reopenClosedTab")}
      </DropdownMenuItem>
      <DropdownMenuSub>
        <DropdownMenuSubTrigger
          data-testid={`workspace-${surface}-archived-agents`}
          disabled={!recovery.available}
        >
          <Archive />
          {t("workspace.tabs.actions.archivedAgents")}
        </DropdownMenuSubTrigger>
        <DropdownMenuPortal>
          <DropdownMenuSubContent className="max-h-80 w-64 overflow-y-auto">
            {recovery.agents.map((agent) => (
              <DropdownMenuItem
                key={agent.id}
                data-testid={`workspace-archived-agent-${agent.id}`}
                onSelect={chooseAgent(agent.id)}
              >
                <span className="truncate">{agent.title || agent.id}</span>
              </DropdownMenuItem>
            ))}
            {recovery.hasMore ? (
              <DropdownMenuItem disabled={recovery.isLoadingMore} onSelect={loadMore}>
                {t("sessions.actions.loadMore")}
              </DropdownMenuItem>
            ) : null}
          </DropdownMenuSubContent>
        </DropdownMenuPortal>
      </DropdownMenuSub>
    </>
  );
}
