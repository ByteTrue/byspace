import React, { useMemo, type ComponentType } from "react";
import invariant from "tiny-invariant";
import { CircleAlert } from "lucide-react";
import { useTranslation } from "react-i18next";
import { formatCaughtValue } from "@/app/root-error-details";
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/ui/alert";
import { Button } from "@/ui/button";
import { workspaceTabTargetsEqual } from "@/workspace-tabs/identity";
import {
  createPaneFocusContextValue,
  PaneFocusProvider,
  PaneProvider,
  type PaneContextValue,
} from "@/panels/pane-context";
import { useStableEvent } from "@/lib/use-stable-event";
import { getPanelRegistration } from "@/panels/panel-registry";
import { ensurePanelsRegistered } from "@/panels/register-panels";
import type { WorkspaceTabDescriptor } from "@/screens/workspace/workspace-tabs-types";
import { RenderProfile } from "@/performance/render-profiler";
import type { WorkspaceFileOpenRequest } from "@/workspace/file-open";
import type { OpenInSidePaneSource } from "@/workspace-tabs/open-beside";
import type { PaneHost } from "@/panels/panel-manifest";

export interface WorkspacePaneContentModel {
  key: string;
  Component: ComponentType;
  paneContextValue: PaneContextValue;
}

export interface BuildWorkspacePaneContentModelInput {
  tab: WorkspaceTabDescriptor;
  normalizedServerId: string;
  normalizedWorkspaceId: string;
  host: PaneHost;
  fileNavigationRevision?: number;
  onOpenTab: (target: WorkspaceTabDescriptor["target"]) => void;
  onOpenPreferredTarget: (
    target: WorkspaceTabDescriptor["target"],
    source: OpenInSidePaneSource,
  ) => void;
  onOpenTargetToSide?: (target: WorkspaceTabDescriptor["target"]) => void;
  onCloseCurrentTab: () => void;
  onRetargetCurrentTab: (target: WorkspaceTabDescriptor["target"]) => void;
  onSetCurrentTabState: (state: WorkspaceTabDescriptor["state"]) => void;
  onOpenWorkspaceFile: (request: WorkspaceFileOpenRequest) => void;
  onOpenImportSheet: () => void;
}

export function buildWorkspacePaneContentModel({
  tab,
  normalizedServerId,
  normalizedWorkspaceId,
  host,
  fileNavigationRevision,
  onOpenTab,
  onOpenPreferredTarget,
  onOpenTargetToSide,
  onCloseCurrentTab,
  onRetargetCurrentTab,
  onSetCurrentTabState,
  onOpenWorkspaceFile,
  onOpenImportSheet,
}: BuildWorkspacePaneContentModelInput): WorkspacePaneContentModel {
  ensurePanelsRegistered();
  const registration = getPanelRegistration(tab.kind);
  invariant(registration, `No panel registration for kind: ${tab.kind}`);
  return {
    key: `${normalizedServerId}:${normalizedWorkspaceId}:${tab.tabId}`,
    Component: registration.component,
    paneContextValue: {
      serverId: normalizedServerId,
      workspaceId: normalizedWorkspaceId,
      host,
      tabId: tab.tabId,
      target: tab.target,
      state: tab.state,
      fileNavigationRevision,
      openTab: onOpenTab,
      openPreferredTarget: onOpenPreferredTarget,
      openTargetToSide: onOpenTargetToSide,
      closeCurrentTab: onCloseCurrentTab,
      retargetCurrentTab: onRetargetCurrentTab,
      setCurrentTabState: onSetCurrentTabState,
      openFileInWorkspace: onOpenWorkspaceFile,
      openImportSheet: onOpenImportSheet,
    },
  };
}

export interface WorkspacePaneContentProps {
  content: WorkspacePaneContentModel;
  isWorkspaceFocused: boolean;
  isPaneFocused: boolean;
  onFocusPane?: () => void;
}

export function WorkspacePaneContent({
  content,
  isWorkspaceFocused,
  isPaneFocused,
  onFocusPane,
}: WorkspacePaneContentProps) {
  const { Component, key, paneContextValue } = content;
  const openTab = useStableEvent(paneContextValue.openTab);
  const openPreferredTarget = useStableEvent(paneContextValue.openPreferredTarget);
  const openTargetToSide = useStableEvent(paneContextValue.openTargetToSide ?? (() => undefined));
  const closeCurrentTab = useStableEvent(paneContextValue.closeCurrentTab);
  const retargetCurrentTab = useStableEvent(paneContextValue.retargetCurrentTab);
  const setCurrentTabState = useStableEvent(paneContextValue.setCurrentTabState);
  const openFileInWorkspace = useStableEvent(paneContextValue.openFileInWorkspace);
  const openImportSheet = useStableEvent(paneContextValue.openImportSheet);
  const stablePaneContextValue = useMemo(
    () => ({
      serverId: paneContextValue.serverId,
      workspaceId: paneContextValue.workspaceId,
      host: paneContextValue.host,
      tabId: paneContextValue.tabId,
      target: paneContextValue.target,
      state: paneContextValue.state,
      fileNavigationRevision: paneContextValue.fileNavigationRevision,
      openTab,
      openPreferredTarget,
      openTargetToSide: paneContextValue.openTargetToSide ? openTargetToSide : undefined,
      closeCurrentTab,
      retargetCurrentTab,
      setCurrentTabState,
      openFileInWorkspace,
      openImportSheet,
    }),
    [
      closeCurrentTab,
      openFileInWorkspace,
      openImportSheet,
      openTab,
      openPreferredTarget,
      openTargetToSide,
      paneContextValue.serverId,
      paneContextValue.fileNavigationRevision,
      paneContextValue.tabId,
      paneContextValue.target,
      paneContextValue.state,
      paneContextValue.workspaceId,
      paneContextValue.host,
      paneContextValue.openTargetToSide,
      retargetCurrentTab,
      setCurrentTabState,
    ],
  );
  const paneFocusValue = useMemo(
    () =>
      createPaneFocusContextValue({
        isWorkspaceFocused,
        isPaneFocused,
        onFocusPane,
      }),
    [isPaneFocused, isWorkspaceFocused, onFocusPane],
  );

  return (
    <RenderProfile
      id={`WorkspacePaneContent:${paneContextValue.target.kind}:${paneContextValue.tabId}`}
    >
      <PaneProvider value={stablePaneContextValue}>
        <PaneFocusProvider value={paneFocusValue}>
          <PanelErrorBoundary
            key={key}
            target={paneContextValue.target}
            panelState={paneContextValue.state}
          >
            <Component />
          </PanelErrorBoundary>
        </PaneFocusProvider>
      </PaneProvider>
    </RenderProfile>
  );
}

interface PanelErrorBoundaryProps {
  target: PaneContextValue["target"];
  panelState: PaneContextValue["state"];
  children: React.ReactNode;
}

interface PanelErrorState {
  error: string | null;
}

class PanelErrorBoundary extends React.Component<PanelErrorBoundaryProps, PanelErrorState> {
  state: PanelErrorState = { error: null };

  static getDerivedStateFromError(error: unknown): PanelErrorState {
    return { error: formatCaughtValue(error) };
  }

  componentDidCatch(error: unknown, { componentStack }: React.ErrorInfo) {
    console.error("[PanelErrorBoundary] Panel render failed", { error, componentStack });
  }

  componentDidUpdate(previous: PanelErrorBoundaryProps, previousState: PanelErrorState) {
    // Retargeting a healthy draft must preserve its mounted panel.
    if (
      previousState.error !== null &&
      this.state.error !== null &&
      (previous.panelState !== this.props.panelState ||
        !workspaceTabTargetsEqual(previous.target, this.props.target))
    ) {
      this.retry();
    }
  }

  retry = () => this.setState({ error: null });

  render() {
    return this.state.error === null ? (
      this.props.children
    ) : (
      <PanelError error={this.state.error} onRetry={this.retry} />
    );
  }
}

function PanelError({ error, onRetry }: { error: string; onRetry: () => void }) {
  const { t } = useTranslation();
  return (
    <div data-testid="workspace-pane-error" className="min-h-0 flex-1 overflow-auto p-4">
      <Alert variant="destructive">
        <CircleAlert />
        <AlertTitle>{t("workspace.panelRenderError")}</AlertTitle>
        <AlertDescription className="whitespace-pre-wrap [overflow-wrap:anywhere]">
          {error}
        </AlertDescription>
        <AlertAction>
          <Button
            data-testid="workspace-pane-error-retry"
            variant="outline"
            size="sm"
            onClick={onRetry}
          >
            {t("common.actions.retry")}
          </Button>
        </AlertAction>
      </Alert>
    </div>
  );
}
