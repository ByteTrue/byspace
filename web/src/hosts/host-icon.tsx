import { useMemo, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ArrowRightLeft, Cloud, Home, Radio, Terminal } from "lucide-react";
import { cn } from "cn";
import { useLocalDaemonServerId } from "@/hooks/use-is-local-daemon";
import {
  describeActiveConnection,
  describeHostConnection,
  resolveHostDisplayConnection,
  type HostConnectionDescriptor,
  type HostConnectionKind,
} from "@/hosts/connection-display";
import { resolveHostIcon, type HostColor } from "@/hosts/appearance";
import { HostIconGlyph, getHostIconComponent } from "@/hosts/host-icon-glyph";
import { useHostRuntimeSnapshot, useHosts } from "@/runtime/host-runtime";
import { probeLatencyMs } from "@/runtime/connection-selection";
import { useSessionStore } from "@/stores/session-store";
import { resolveHostRefusal } from "@/hosts/host-refusal";

export { HostIconGlyph, getHostIconComponent };

export function HostIcon({
  serverId,
  size = 14,
  strokeWidth = 2,
  color,
  fallbackColor,
  className,
}: {
  serverId: string;
  size?: number;
  strokeWidth?: number;
  color?: HostColor;
  fallbackColor?: string;
  className?: string;
}) {
  const hosts = useHosts();
  const host = useMemo(
    () => hosts.find((candidate) => candidate.serverId === serverId) ?? null,
    [hosts, serverId],
  );
  const detectedMachineKind = useSessionStore(
    (state) => state.sessions[serverId]?.serverInfo?.machineKind ?? null,
  );
  const icon = resolveHostIcon({
    appearance: host?.appearance,
    detectedMachineKind,
  });
  return (
    <HostIconGlyph
      icon={icon}
      color={color ?? host?.appearance.color ?? "none"}
      size={size}
      strokeWidth={strokeWidth}
      fallbackColor={fallbackColor}
      className={className}
    />
  );
}

const TAILSCALE_DOTS = [
  { id: "0-0", cx: 4, cy: 4, emphasized: false },
  { id: "0-1", cx: 12, cy: 4, emphasized: true },
  { id: "0-2", cx: 20, cy: 4, emphasized: false },
  { id: "1-0", cx: 4, cy: 12, emphasized: true },
  { id: "1-1", cx: 12, cy: 12, emphasized: true },
  { id: "1-2", cx: 20, cy: 12, emphasized: true },
  { id: "2-0", cx: 4, cy: 20, emphasized: false },
  { id: "2-1", cx: 12, cy: 20, emphasized: true },
  { id: "2-2", cx: 20, cy: 20, emphasized: false },
] as const;

function TailscaleIcon({ size = 11, className }: { size?: number; className?: string }) {
  const dotRadius = 2.1;
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      className={className}
      aria-hidden="true"
    >
      {TAILSCALE_DOTS.map((dot) => (
        <circle
          key={dot.id}
          cx={dot.cx}
          cy={dot.cy}
          r={dotRadius}
          fill="currentColor"
          fillOpacity={dot.emphasized ? 1 : 0.32}
        />
      ))}
    </svg>
  );
}

const CONNECTION_KIND_ICONS = {
  local: Home,
  relay: Cloud,
  ssh: Terminal,
  routed: ArrowRightLeft,
  direct: Radio,
} as const;

export function ConnectionKindIcon({
  kind,
  size = 11,
  className,
}: {
  kind: HostConnectionKind;
  size?: number;
  className?: string;
}) {
  if (kind === "tailscale") {
    return <TailscaleIcon size={size} className={cn("text-muted-foreground", className)} />;
  }
  const Icon = CONNECTION_KIND_ICONS[kind];
  return <Icon size={size} strokeWidth={2} className={cn("text-muted-foreground", className)} />;
}

export function useHostConnectionDescriptor(serverId: string): HostConnectionDescriptor | null {
  const hosts = useHosts();
  const host = useMemo(
    () => hosts.find((candidate) => candidate.serverId === serverId) ?? null,
    [hosts, serverId],
  );
  const snapshot = useHostRuntimeSnapshot(serverId);
  const localServerId = useLocalDaemonServerId();
  const activeConnection = snapshot?.activeConnection ?? null;
  const fallbackConnection = resolveHostDisplayConnection(host);
  const displayedType = activeConnection?.type ?? fallbackConnection?.type ?? null;
  const displaysNonLocalRoute =
    displayedType === "relay" || displayedType === "routed" || displayedType === "remoteSsh";
  const isLocalHost =
    localServerId !== null && localServerId === serverId && !displaysNonLocalRoute;

  return useMemo(() => {
    let originServerId: string | null = null;
    if (activeConnection?.type === "routed") {
      originServerId = activeConnection.endpoint;
    } else if (fallbackConnection?.type === "routed") {
      originServerId = fallbackConnection.originServerId;
    }
    const originLabel =
      originServerId !== null
        ? (hosts.find((candidate) => candidate.serverId === originServerId)?.label ?? null)
        : null;
    const options = { isLocalHost, originLabel };
    const active = describeActiveConnection(activeConnection, options);
    if (active) {
      return active;
    }
    return describeHostConnection(fallbackConnection, options);
  }, [activeConnection, fallbackConnection, hosts, isLocalHost]);
}

export function HostConnectionLine({
  serverId,
  trailing,
  className,
  compact = false,
}: {
  serverId: string;
  trailing?: ReactNode;
  className?: string;
  compact?: boolean;
}) {
  const { t } = useTranslation();
  const descriptor = useHostConnectionDescriptor(serverId);
  if (!descriptor) {
    return null;
  }
  const kindLabel = t(`settings.host.connectionKinds.${descriptor.kind}`);
  const detail = compact ? null : descriptor.detail;
  return (
    <span
      className={cn(
        "inline-flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground",
        className,
      )}
    >
      <ConnectionKindIcon kind={descriptor.kind} size={11} className="shrink-0" />
      <span className="truncate">
        {kindLabel}
        {detail ? ` · ${detail}` : ""}
      </span>
      {trailing}
    </span>
  );
}

export function HostLatencyLabel({
  serverId,
  className,
}: {
  serverId: string;
  className?: string;
}) {
  const { t } = useTranslation();
  const snapshot = useHostRuntimeSnapshot(serverId);
  const activeConnectionId = snapshot?.activeConnectionId ?? null;
  const activeProbe = activeConnectionId
    ? snapshot?.probeByConnectionId.get(activeConnectionId)
    : undefined;
  const latencyMs = probeLatencyMs(activeProbe);
  if (snapshot?.connectionStatus !== "online" || latencyMs === null) {
    if (
      (snapshot?.connectionStatus === "offline" || snapshot?.connectionStatus === "error") &&
      snapshot.helloRejection
    ) {
      return (
        <span
          className={cn(
            "shrink-0 truncate text-[11px] leading-[normal] text-muted-foreground",
            className,
          )}
        >
          {
            resolveHostRefusal({
              rejection: snapshot.helloRejection,
              hostName: serverId,
              t,
              canUpdateApp: true,
              canScanQr: false,
            }).shortStatus
          }
        </span>
      );
    }
    return null;
  }
  const rounded = Math.max(1, Math.round(latencyMs));
  return (
    <span
      className={cn("shrink-0 font-mono text-[11px] tabular-nums text-muted-foreground", className)}
    >
      {rounded}ms
    </span>
  );
}
