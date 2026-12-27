import "../index.css";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useMemo, useState, type ReactNode } from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { ToastApiProvider, ToastProvider, useToast } from "@/contexts/toast-context";
import { useArchiveAgent } from "@/hooks/use-archive-agent";
import { i18n } from "@/i18n/i18next";
import type { Agent } from "@/stores/session-store";
import { useSessionStore } from "@/stores/session-store";
import { useArchiveFinishedSubagents } from "@/subagents/use-archive-finished";
import type { BySpaceSubagentRow } from "@/subagents/select";
import { SubagentsTrack } from "@/subagents/track";
import { TooltipProvider } from "@/ui/tooltip";
import type { ToastApi, ToastShowOptions } from "@/widgets/toast-host";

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

type ToastFailureMode = "none" | "archive-failure" | "all";

interface ToastShowAttempt {
  kind: "archive-failure" | "fallback" | "other";
  content: ReactNode;
  options: ToastShowOptions | undefined;
}

let toastFailureMode: ToastFailureMode = "none";
let toastAttempts: ToastShowAttempt[] = [];

function FaultyToastProvider({ children }: { children: ReactNode }) {
  const toast = useToast();
  const api = useMemo<ToastApi>(
    () => ({
      ...toast,
      show(content, options) {
        let kind: ToastShowAttempt["kind"] = "other";
        if (options?.testID === "archive-agent-failure-toast") {
          kind = "archive-failure";
        } else if (options?.id?.startsWith("archive-agent-failure:")) {
          kind = "fallback";
        }
        toastAttempts.push({ kind, content, options });
        if (
          toastFailureMode === "all" ||
          (toastFailureMode === "archive-failure" && kind === "archive-failure")
        ) {
          throw new Error("toast host unavailable");
        }
        toast.show(content, options);
      },
    }),
    [toast],
  );
  return <ToastApiProvider api={api}>{children}</ToastApiProvider>;
}

function DirectArchiveControls() {
  const { archiveAgent, isArchivingAgent } = useArchiveAgent();
  const toast = useToast();
  const [outcome, setOutcome] = useState("idle");
  const target = { serverId: SERVER_ID, agentId: CHILD_ID };
  const isArchiving = isArchivingAgent(target);
  return (
    <>
      <button
        type="button"
        onClick={() =>
          toast.show("Previous action", {
            durationMs: null,
            onDismiss: () => {
              throw new Error("previous dismiss callback failed");
            },
          })
        }
      >
        Show previous action
      </button>
      <button type="button" onClick={() => void archiveAgent(target)}>
        Archive now
      </button>
      <button
        type="button"
        onClick={() => {
          void archiveAgent(target).then(
            () => setOutcome("settled"),
            (error) =>
              setOutcome(error instanceof Error ? `rejected:${error.message}` : "rejected:unknown"),
          );
        }}
      >
        Archive and report outcome
      </button>
      <div data-testid="archive-status">{isArchiving ? "archiving" : "idle"}</div>
      <div data-testid="archive-outcome">{outcome}</div>
    </>
  );
}

let root: Root;
let container: HTMLDivElement;

beforeEach(async () => {
  await i18n.changeLanguage("en");
  toastFailureMode = "none";
  toastAttempts = [];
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
          <FaultyToastProvider>
            <TooltipProvider>
              <ArchiveFinishedTrack />
              <DirectArchiveControls />
            </TooltipProvider>
          </FaultyToastProvider>
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
});

afterEach(async () => {
  toastFailureMode = "none";
  toastAttempts = [];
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

it("shows the generic fallback when replacing a toast whose dismissal callback throws", async () => {
  await page.getByRole("button", { name: "Show previous action", exact: true }).click();
  await expect.element(page.getByText("Previous action", { exact: true })).toBeVisible();

  await page.getByRole("button", { name: "Archive now", exact: true }).click();

  const notice = page.getByTestId("app-toast-message");
  await expect.element(notice).toHaveTextContent("An unexpected error occurred.");
  expect(notice.element().textContent).not.toContain("previous dismiss callback failed");
  expect(notice.element().textContent).not.toContain("connection");
  await expect.element(page.getByTestId("archive-agent-failure-toast")).not.toBeInTheDocument();
  expect(toastAttempts.map((attempt) => attempt.kind)).toEqual([
    "other",
    "archive-failure",
    "fallback",
  ]);
});

it("contains a fallback presentation failure instead of rejecting a direct archive caller", async () => {
  toastFailureMode = "all";

  await page.getByRole("button", { name: "Archive and report outcome", exact: true }).click();

  await expect.element(page.getByTestId("archive-outcome")).toHaveTextContent("settled");
  expect(toastAttempts.map((attempt) => attempt.kind)).toEqual(["archive-failure", "fallback"]);
  expect(toastAttempts[1]?.content).toBe("An unexpected error occurred.");
  expect(document.body.textContent ?? "").not.toContain("toast host unavailable");
  await expect
    .element(page.getByRole("button", { name: "Retry", exact: true }))
    .not.toBeInTheDocument();
});

it("shows the generic fallback when the failure toast throws during Retry", async () => {
  await page.getByRole("button", { name: "Archive now", exact: true }).click();
  await expect.element(page.getByTestId("archive-agent-failure-toast")).toBeVisible();
  toastFailureMode = "archive-failure";

  await page.getByRole("button", { name: "Retry", exact: true }).click();

  const notice = page.getByTestId("app-toast-message");
  await expect.element(notice).toHaveTextContent("An unexpected error occurred.");
  await expect.element(page.getByTestId("archive-agent-failure-toast")).not.toBeInTheDocument();
  expect(toastAttempts.map((attempt) => attempt.kind)).toEqual([
    "archive-failure",
    "archive-failure",
    "fallback",
  ]);
});

it("contains a fallback presentation failure on Retry without an unhandled rejection", async () => {
  await page.getByRole("button", { name: "Archive now", exact: true }).click();
  await expect.element(page.getByTestId("archive-agent-failure-toast")).toBeVisible();
  toastFailureMode = "all";

  await page.getByRole("button", { name: "Retry", exact: true }).click();

  await vi.waitFor(() => {
    expect(toastAttempts.map((attempt) => attempt.kind)).toEqual([
      "archive-failure",
      "archive-failure",
      "fallback",
    ]);
  });
  expect(toastAttempts[2]?.content).toBe("An unexpected error occurred.");
  expect(document.body.textContent ?? "").not.toContain("toast host unavailable");
  await expect.element(page.getByTestId("archive-agent-failure-toast")).not.toBeInTheDocument();
  await expect.element(page.getByTestId("archive-status")).toHaveTextContent("idle");
});
