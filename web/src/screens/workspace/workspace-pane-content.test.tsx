/**
 * @vitest-environment jsdom
 */
import { act, within } from "@testing-library/react";
import React, { useEffect } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  buildWorkspacePaneContentModel,
  WorkspacePaneContent,
} from "@/screens/workspace/workspace-pane-content";
import type { WorkspaceTabDescriptor } from "@/screens/workspace/workspace-tabs-types";
import { usePaneContext, usePaneFocus, type PaneContextValue } from "@/panels/pane-context";

vi.mock("@/panels/register-panels", () => ({
  ensurePanelsRegistered: vi.fn(),
}));

vi.mock("@/panels/panel-registry", () => ({
  getPanelRegistration: () => ({
    kind: "agent",
    component: ProbePanel,
    useDescriptor: vi.fn(),
  }),
}));

interface ProbeSnapshot {
  paneContextValue: PaneContextValue;
  focus: ReturnType<typeof usePaneFocus>;
}

const snapshots: ProbeSnapshot[] = [];
const mountCount = vi.fn();
const unmountCount = vi.fn();

function ProbePanel() {
  const paneContextValue = usePaneContext();
  const focus = usePaneFocus();
  snapshots.push({ paneContextValue, focus });

  useEffect(() => {
    mountCount();
    return () => {
      unmountCount();
    };
  }, []);

  return null;
}

const agentTab: WorkspaceTabDescriptor = {
  key: "agent_agent-a",
  tabId: "agent_agent-a",
  kind: "agent",
  target: { kind: "agent", agentId: "agent-a" },
};

function buildContent(tab: WorkspaceTabDescriptor = agentTab, host: "main" | "explorer" = "main") {
  return buildWorkspacePaneContentModel({
    tab,
    normalizedServerId: "server-a",
    normalizedWorkspaceId: "workspace-a",
    host,
    onOpenTab: vi.fn(),
    onOpenPreferredTarget: vi.fn(),
    onOpenTargetToSide: vi.fn(),
    onCloseCurrentTab: vi.fn(),
    onRetargetCurrentTab: vi.fn(),
    onSetCurrentTabState: vi.fn(),
    onOpenWorkspaceFile: vi.fn(),
    onOpenImportSheet: vi.fn(),
  });
}

describe("WorkspacePaneContent", () => {
  let root: Root | null = null;
  let container: HTMLElement | null = null;

  afterEach(() => {
    if (root) {
      act(() => {
        root?.unmount();
      });
    }
    root = null;
    container?.remove();
    container = null;
    snapshots.length = 0;
    mountCount.mockClear();
    unmountCount.mockClear();
    vi.restoreAllMocks();
  });

  it("isolates repeated failures and retries without losing a sibling draft or scroll position", () => {
    container = document.createElement("div");
    document.body.appendChild(container);
    root = createRoot(container);
    const error = vi.spyOn(console, "error").mockImplementation(() => undefined);
    const failure = new Error("probe panel failed");
    let broken = false;
    function FailingPanel() {
      const { tabId } = usePaneContext();
      if (broken) throw failure;
      return <span>{tabId}</span>;
    }
    function Draft() {
      return <textarea />;
    }
    const sibling = { ...buildContent(), Component: Draft };
    const content = { ...buildContent(agentTab, "explorer"), Component: FailingPanel };
    const renderPanes = () =>
      act(() => {
        root?.render(
          <>
            <WorkspacePaneContent content={sibling} isPaneFocused={false} isWorkspaceFocused />
            <WorkspacePaneContent content={content} isPaneFocused isWorkspaceFocused />
          </>,
        );
      });
    renderPanes();
    const view = within(container);
    const draft = view.getByRole("textbox");
    if (!(draft instanceof HTMLTextAreaElement)) throw new Error("Expected a draft");
    draft.value = "unsaved draft";
    draft.scrollTop = 32;
    broken = true;
    renderPanes();
    expect(view.getByRole("alert").textContent).not.toContain(failure.message);
    expect(error).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({
        error: failure,
        componentStack: expect.stringContaining("FailingPanel"),
      }),
    );
    act(() => view.getByRole("button").click());
    expect(view.getByRole("alert").textContent).toContain("workspace.panelRenderError");
    broken = false;
    act(() => view.getByRole("button").click());
    expect(view.queryByRole("alert")).toBeNull();
    expect(view.getByText(agentTab.tabId).textContent).toBe(agentTab.tabId);
    expect(view.getByRole("textbox")).toBe(draft);
    expect(draft.value).toBe("unsaved draft");
    expect(draft.scrollTop).toBe(32);
  });

  it.each<[string, WorkspaceTabDescriptor]>([
    ["tab", { ...agentTab, tabId: "second" }],
    ["target", { ...agentTab, target: { kind: "agent", agentId: "other" } }],
    ["state", { ...agentTab, state: { revision: 2 } }],
  ])("recovers on %s change but not a focus update", (_, next) => {
    container = document.createElement("div");
    document.body.appendChild(container);
    root = createRoot(container);
    vi.spyOn(console, "error").mockImplementation(() => undefined);
    let broken = true;
    function Panel() {
      if (broken) throw new Error("failed");
      return <span>Recovered</span>;
    }
    const renderPanel = (tab: WorkspaceTabDescriptor, focused: boolean) =>
      act(() => {
        root?.render(
          <WorkspacePaneContent
            content={{ ...buildContent(tab), Component: Panel }}
            isPaneFocused={focused}
            isWorkspaceFocused
          />,
        );
      });
    renderPanel(agentTab, true);
    broken = false;
    renderPanel(agentTab, false);
    expect(within(container).getByRole("alert").textContent).toContain(
      "workspace.panelRenderError",
    );
    renderPanel(next, true);
    expect(within(container).getByText("Recovered").textContent).toBe("Recovered");
  });

  it("updates focus without remounting panel content or replacing pane identity", () => {
    container = document.createElement("div");
    document.body.appendChild(container);
    root = createRoot(container);
    const content = buildContent();

    act(() => {
      root?.render(
        <WorkspacePaneContent content={content} isPaneFocused={false} isWorkspaceFocused={true} />,
      );
    });
    act(() => {
      root?.render(
        <WorkspacePaneContent content={content} isPaneFocused isWorkspaceFocused={true} />,
      );
    });

    expect(mountCount).toHaveBeenCalledTimes(1);
    expect(unmountCount).not.toHaveBeenCalled();
    expect(snapshots).toHaveLength(2);
    expect(snapshots[1]?.paneContextValue).toBe(snapshots[0]?.paneContextValue);
    expect(snapshots[0]?.focus).toEqual({
      isWorkspaceFocused: true,
      isPaneFocused: false,
      isInteractive: false,
      focusPane: expect.any(Function),
    });
    expect(snapshots[1]?.focus).toEqual({
      isWorkspaceFocused: true,
      isPaneFocused: true,
      isInteractive: true,
      focusPane: expect.any(Function),
    });
  });

  it("exposes the pane host to its content", () => {
    container = document.createElement("div");
    document.body.appendChild(container);
    root = createRoot(container);

    act(() => {
      root?.render(
        <WorkspacePaneContent
          content={buildContent(agentTab, "explorer")}
          isPaneFocused
          isWorkspaceFocused
        />,
      );
    });

    expect(snapshots[0]?.paneContextValue.host).toBe("explorer");
  });

  it("keeps pane content mounted when a draft tab is retargeted in place", () => {
    container = document.createElement("div");
    document.body.appendChild(container);
    root = createRoot(container);

    const draftContent = buildContent({
      key: "draft-a",
      tabId: "draft-a",
      kind: "draft",
      target: { kind: "draft", draftId: "draft-a" },
    });
    const agentContent = buildContent({
      key: "draft-a",
      tabId: "draft-a",
      kind: "agent",
      target: { kind: "agent", agentId: "agent-a" },
    });

    act(() => {
      root?.render(
        <WorkspacePaneContent content={draftContent} isPaneFocused isWorkspaceFocused={true} />,
      );
    });
    act(() => {
      root?.render(
        <WorkspacePaneContent content={agentContent} isPaneFocused isWorkspaceFocused={true} />,
      );
    });

    expect(mountCount).toHaveBeenCalledTimes(1);
    expect(unmountCount).not.toHaveBeenCalled();
    expect(snapshots).toHaveLength(2);
    expect(snapshots[1]?.paneContextValue.tabId).toBe("draft-a");
    expect(snapshots[1]?.paneContextValue.target).toEqual({
      kind: "agent",
      agentId: "agent-a",
    });
  });
});
