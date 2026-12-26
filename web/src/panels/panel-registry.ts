import type { ComponentType } from "react";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import invariant from "tiny-invariant";
export type { PaneHost } from "@/panels/panel-manifest";
import type { WorkspaceTabTarget } from "@/workspace-tabs/model";
import type { SidebarStateBucket } from "@/sidebar/agent-state";

export interface PanelIconProps {
  size: number;
  color: string;
  strokeWidth?: number;
}

export interface PanelDescriptor {
  label: string;
  subtitle: string;
  tooltip: string;
  titleState: "ready" | "loading";
  icon: ComponentType<PanelIconProps>;
  statusBucket: SidebarStateBucket | null;
  closable?: boolean;
}

export interface PanelDescriptorContext {
  serverId: string;
  workspaceId: string;
  tabId: string;
}

export interface PanelPresentation {
  label: (t: TFunction) => string;
  subtitle: (t: TFunction) => string;
  tooltip: (t: TFunction) => string;
  icon: ComponentType<PanelIconProps>;
}

export interface PanelRegistration {
  kind: WorkspaceTabTarget["kind"];
  component: ComponentType;
  presentation?: PanelPresentation;
  useDescriptor(target: WorkspaceTabTarget, context: PanelDescriptorContext): PanelDescriptor;
}

type PanelImplementation =
  | {
      component: ComponentType;
      presentation: PanelPresentation;
      useDescriptor?: PanelRegistration["useDescriptor"];
    }
  | {
      component: ComponentType;
      presentation?: never;
      useDescriptor: PanelRegistration["useDescriptor"];
    };

function createStaticDescriptorHook(
  presentation: PanelPresentation,
): PanelRegistration["useDescriptor"] {
  return function useStaticPanelDescriptor(): PanelDescriptor {
    const { t } = useTranslation();
    return {
      label: presentation.label(t),
      subtitle: presentation.subtitle(t),
      tooltip: presentation.tooltip(t),
      titleState: "ready",
      icon: presentation.icon,
      statusBucket: null,
    };
  };
}

export function definePanel<K extends WorkspaceTabTarget["kind"]>(
  kind: K,
  implementation: PanelImplementation,
): PanelRegistration {
  let useDescriptor = implementation.useDescriptor;
  if (!useDescriptor) {
    invariant(implementation.presentation, `Panel ${kind} requires a presentation`);
    useDescriptor = createStaticDescriptorHook(implementation.presentation);
  }
  return {
    kind,
    component: implementation.component,
    presentation: implementation.presentation,
    useDescriptor,
  };
}

const panelRegistry = new Map<WorkspaceTabTarget["kind"], PanelRegistration>();

export function registerPanel(registration: PanelRegistration): void {
  panelRegistry.set(registration.kind, registration);
}

export function getPanelRegistration(
  kind: WorkspaceTabTarget["kind"],
): PanelRegistration | undefined {
  return panelRegistry.get(kind);
}
