// Port of archive/expo-app:packages/app/src/screens/workspace/workspace-tab-presentation.tsx: the same
// presentation resolver; the icon and option row are DOM.
import { useMemo, type ComponentType, type ReactElement, type ReactNode } from "react";
import { CircleAlert } from "lucide-react";
import { useTranslation } from "react-i18next";
import invariant from "tiny-invariant";
import { StatusRing } from "@/widgets/status-ring";
import { usePanelInstanceAttributes } from "@/panels/panel-instance-attributes";
import { getPanelRegistration, type PanelIconProps } from "@/panels/panel-registry";
import { ensurePanelsRegistered } from "@/panels/register-panels";
import type { WorkspaceTabDescriptor } from "@/screens/workspace/workspace-tabs-types";
import type { SurfaceBackdrop } from "@/styles/surface-backdrop";
import type { SidebarStateBucket } from "@/sidebar/agent-state";
import { cn } from "cn";

export interface WorkspaceTabPresentation {
  key: string;
  kind: WorkspaceTabDescriptor["kind"];
  label: string;
  subtitle: string;
  tooltip: string;
  modified: boolean;
  titleState: "ready" | "loading";
  icon: ComponentType<PanelIconProps>;
  statusBucket: SidebarStateBucket | null;
  closable: boolean;
}

interface WorkspaceTabPresentationResolverProps {
  tab: WorkspaceTabDescriptor;
  serverId: string;
  workspaceId: string;
  children: (presentation: WorkspaceTabPresentation) => ReactNode;
}

export function WorkspaceTabPresentationResolver({
  tab,
  serverId,
  workspaceId,
  children,
}: WorkspaceTabPresentationResolverProps): ReactElement {
  ensurePanelsRegistered();
  const registration = getPanelRegistration(tab.kind);
  invariant(registration, `No panel registration for kind: ${tab.kind}`);
  return (
    <WorkspaceTabPresentationResolverInner
      key={`${tab.key}:${tab.kind}`}
      registration={registration}
      tab={tab}
      serverId={serverId}
      workspaceId={workspaceId}
    >
      {children}
    </WorkspaceTabPresentationResolverInner>
  );
}

function WorkspaceTabPresentationResolverInner({
  registration,
  tab,
  serverId,
  workspaceId,
  children,
}: WorkspaceTabPresentationResolverProps & {
  registration: NonNullable<ReturnType<typeof getPanelRegistration>>;
}): ReactElement {
  const descriptor = registration.useDescriptor(tab.target as never, {
    serverId,
    workspaceId,
    tabId: tab.tabId,
  });
  const attributes = usePanelInstanceAttributes({ serverId, workspaceId, tabId: tab.tabId });
  const presentation = useMemo(
    () => ({
      key: tab.key,
      kind: tab.kind,
      label: descriptor.label,
      subtitle: descriptor.subtitle,
      tooltip: descriptor.tooltip,
      modified: attributes.modified,
      titleState: descriptor.titleState,
      icon: descriptor.icon,
      statusBucket: descriptor.statusBucket,
      closable: descriptor.closable !== false,
    }),
    [
      descriptor.closable,
      descriptor.icon,
      descriptor.label,
      descriptor.tooltip,
      descriptor.statusBucket,
      descriptor.subtitle,
      descriptor.titleState,
      tab.key,
      tab.kind,
      attributes.modified,
    ],
  );
  return <>{children(presentation)}</>;
}

const STATUS_DOT_CLASS: Partial<Record<SidebarStateBucket, string>> = {
  failed: "bg-status-dot-danger",
  attention: "bg-status-dot-success",
};

const BACKDROP_BORDER: Record<string, string> = {
  surface0: "border-background",
  surface1: "border-card",
};

/**
 * The tab's panel icon with its agent status on the bottom-right corner: the running ring, a
 * failed or attention dot, or the needs-input alert. Same offsets as the Expo app.
 */
export function WorkspaceTabIcon({
  presentation,
  active = false,
  size = 14,
  strokeWidth,
  backdrop,
}: {
  presentation: WorkspaceTabPresentation;
  active?: boolean;
  size?: number;
  strokeWidth?: number;
  statusDotBorderColor?: string;
  backdrop: SurfaceBackdrop;
}): ReactElement {
  const bucket = presentation.statusBucket;
  const dotClass = bucket ? STATUS_DOT_CLASS[bucket] : undefined;
  const Icon = presentation.icon;
  const frameStyle = useMemo(() => ({ width: size, height: size }), [size]);
  return (
    <span
      className={cn(
        "relative flex shrink-0 items-center justify-center",
        active ? "text-foreground" : "text-muted-foreground",
      )}
      style={frameStyle}
    >
      <Icon size={size} color="currentColor" strokeWidth={strokeWidth} />
      {bucket === "running" ? (
        <span
          className="absolute -right-1 -bottom-1 flex"
          role="progressbar"
          aria-label="Agent running"
        >
          <StatusRing backdrop={backdrop} />
        </span>
      ) : null}
      {dotClass ? (
        <span
          className={cn(
            "absolute -right-0.5 -bottom-0.5 size-2 rounded-full border",
            dotClass,
            BACKDROP_BORDER[backdrop] ?? "border-background",
          )}
        />
      ) : null}
      {bucket === "needs_input" ? (
        <span className="absolute -right-[3px] -bottom-[3px] flex">
          <CircleAlert
            size={12}
            className="fill-status-dot-warning text-background"
            aria-hidden="true"
          />
        </span>
      ) : null}
    </span>
  );
}

export function WorkspaceTabOptionRow({
  presentation,
  selected,
  trailingAccessory,
  statusId,
}: {
  statusId?: string;
  presentation: WorkspaceTabPresentation;
  selected: boolean;
  trailingAccessory?: ReactNode;
}): ReactElement {
  const { t } = useTranslation();
  return (
    <span className="flex min-w-0 flex-1 items-center gap-2">
      <span className="flex w-4 items-center justify-center">
        <WorkspaceTabIcon presentation={presentation} active={selected} backdrop="surface0" />
      </span>
      <span className="min-w-0 flex-1 truncate">
        {presentation.titleState === "loading" ? t("workspace.tabs.loading") : presentation.label}
      </span>
      {presentation.kind === "agent" && presentation.statusBucket ? (
        <span className="shrink-0 text-xs text-muted-foreground" id={statusId}>
          {t(`workspace.tabs.switcher.status.${presentation.statusBucket}`)}
        </span>
      ) : null}
      {presentation.modified ? (
        <span
          className="size-2 shrink-0 rounded-full bg-muted-foreground"
          aria-label={t("workspace.tabs.modified")}
        />
      ) : null}
      {trailingAccessory}
    </span>
  );
}
