import "../index.css";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it } from "vitest";
import { page } from "vitest/browser";
import { ToastProvider } from "@/contexts/toast-context";
import { i18n } from "@/i18n/i18next";
import type { Agent } from "@/stores/session-store";
import { useSessionStore } from "@/stores/session-store";
import { useArchiveFinishedSubagents } from "@/subagents/use-archive-finished";
import type { BySpaceSubagentRow } from "@/subagents/select";
import { SubagentsTrack } from "@/subagents/track";
import { TooltipProvider } from "@/ui/tooltip";

const SERVER_ID = "server-a";
const PARENT_ID = "parent-agent";
const CHILD_ID = "child-agent";

function makeAgent(overrides: Partial<Agent> = {}): Agent {
  return {
    serverId: SERVER_ID,
    id: CHILD_ID,
    provider: "codex",
    status: "idle",
    createdAt: new Date("2026-04-01T03:00:00.000Z"),
    updatedAt: new Date("2026-04-01T03:00:00.000Z"),
    lastUserMessageAt: null,
    lastActivityAt: new Date("2026-04-01T03:00:00.000Z"),
    capabilities: {
      supportsStreaming: true,
      supportsSessionPersistence: true,
      supportsDynamicModes: true,
      supportsMcpServers: true,
      supportsReasoningStream: true,
      supportsToolInvocations: true,
      supportsRewindConversation: false,
      supportsRewindFiles: false,
      supportsRewindBoth: false,
    },
    currentModeId: null,
    availableModes: [],
    pendingPermissions: [],
    persistence: null,
    title: "Child agent",
    cwd: "/repo",
    model: null,
    parentAgentId: PARENT_ID,
    labels: {},
    archivedAt: null,
    turn: { phase: "idle", cancellationRequestId: null },
    ...overrides,
  };
}

const CHILD_ROWS: BySpaceSubagentRow[] = [
  {
    kind: "byspace",
    id: CHILD_ID,
    provider: "codex",
    title: "Child agent",
    description: null,
    subtitle: null,
    status: "idle",
    turn: { phase: "idle", cancellationRequestId: null },
    requiresAttention: false,
    createdAt: new Date("2026-04-01T03:00:00.000Z"),
  },
];

function ArchiveFinishedTrack() {
  const capability = useArchiveFinishedSubagents({
    serverId: SERVER_ID,
    parentAgentId: PARENT_ID,
    rows: CHILD_ROWS,
  });
  return (
    <SubagentsTrack
      serverId={SERVER_ID}
      rows={CHILD_ROWS}
      onOpenSubagent={() => undefined}
      onOpenProviderSubagent={() => undefined}
      onArchiveSubagent={() => undefined}
      onArchiveFinished={() => void capability.archiveFinished()}
      archiveFinishedStatus={capability.status}
    />
  );
}

let root: Root;
let container: HTMLDivElement;

beforeEach(async () => {
  await i18n.changeLanguage("en");
  useSessionStore.getState().initializeSession(SERVER_ID, null);
  useSessionStore.getState().setAgents(SERVER_ID, new Map([[CHILD_ID, makeAgent()]]));
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  flushSync(() =>
    root.render(
      <QueryClientProvider client={queryClient}>
        <ToastProvider>
          <TooltipProvider>
            <ArchiveFinishedTrack />
          </TooltipProvider>
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
});

afterEach(async () => {
  flushSync(() => root.unmount());
  container.remove();
  useSessionStore.getState().clearSession(SERVER_ID);
  await i18n.changeLanguage("en");
});

it("keeps archive-finished failures inline with retry and no failure toast", async () => {
  await page.getByTestId("subagents-track-header").click();
  await page.getByTestId("subagents-track-archive-finished").click();

  await expect
    .element(page.getByTestId("subagents-track-archive-failed"))
    .toHaveTextContent("Retry (1/1)");
  await expect.element(page.getByTestId(`subagents-track-row-${CHILD_ID}`)).toBeVisible();
  await expect.element(page.getByTestId("archive-agent-failure-toast")).not.toBeInTheDocument();
  await expect.element(page.getByTestId("app-toast-message")).not.toBeInTheDocument();
});
