import type { CSSProperties } from "react";
import {
  Box,
  Cloud,
  Cpu,
  HardDrive,
  Laptop,
  Monitor,
  PcCase,
  Server,
  Terminal,
  type LucideIcon,
} from "lucide-react";
import { cn } from "cn";
import type { HostColor, HostIcon } from "@/hosts/appearance";
import { identityColor } from "@/styles/identity-colors";

const HOST_ICON_COMPONENTS: Record<HostIcon, LucideIcon> = {
  server: Server,
  laptop: Laptop,
  desktop: Monitor,
  mini: HardDrive,
  workstation: PcCase,
  cloud: Cloud,
  container: Box,
  board: Cpu,
  terminal: Terminal,
};

export function getHostIconComponent(icon: HostIcon): LucideIcon {
  return HOST_ICON_COMPONENTS[icon] ?? Server;
}

export function HostIconGlyph({
  icon,
  color = "none",
  size = 13,
  strokeWidth = 2,
  fallbackColor,
  className,
  style,
}: {
  icon: HostIcon;
  color?: HostColor;
  size?: number;
  strokeWidth?: number;
  fallbackColor?: string;
  className?: string;
  style?: CSSProperties;
}) {
  const IconComponent = getHostIconComponent(icon);
  const resolvedColor = color === "none" ? fallbackColor : identityColor(color);
  return (
    <IconComponent
      size={size}
      strokeWidth={strokeWidth}
      color={resolvedColor}
      className={cn(color === "none" && !fallbackColor && "text-muted-foreground", className)}
      style={style}
    />
  );
}
