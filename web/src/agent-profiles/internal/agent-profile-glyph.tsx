// Port of archive/expo-app:packages/app/src/agent-profiles/internal/agent-profile-glyph.tsx: a profile's icon in
// its identity colour (muted when it has none), the same everywhere a profile is drawn.
import {
  BookOpen,
  Boxes,
  Brain,
  Bug,
  Cloud,
  Code,
  Compass,
  Cpu,
  Database,
  Eye,
  Feather,
  FileText,
  FlaskConical,
  GitBranch,
  Globe,
  Hammer,
  Layers,
  Microscope,
  Package,
  Palette,
  Pencil,
  Rocket,
  Search,
  Server,
  Shield,
  Sparkles,
  Star,
  Terminal,
  TestTube,
  Wrench,
  type LucideIcon,
} from "lucide-react";
import {
  resolveAgentProfileColor,
  resolveAgentProfileIconKey,
  type AgentProfileColor,
  type AgentProfileIconKey,
} from "@/agent-profiles/internal/profile-appearance";
import { identityForeground } from "@/styles/identity-colors";
import { ICON_SIZE } from "@/styles/theme";
import { useThemeObject } from "@/app/theme-object";
import { getProviderIcon } from "@/widgets/provider-icons";

const ICONS: Record<AgentProfileIconKey, LucideIcon> = {
  code: Code,
  terminal: Terminal,
  bug: Bug,
  wrench: Wrench,
  hammer: Hammer,
  flask: FlaskConical,
  testTube: TestTube,
  microscope: Microscope,
  search: Search,
  eye: Eye,
  palette: Palette,
  feather: Feather,
  pencil: Pencil,
  fileText: FileText,
  book: BookOpen,
  rocket: Rocket,
  package: Package,
  boxes: Boxes,
  server: Server,
  database: Database,
  cpu: Cpu,
  cloud: Cloud,
  globe: Globe,
  gitBranch: GitBranch,
  layers: Layers,
  compass: Compass,
  brain: Brain,
  sparkles: Sparkles,
  shield: Shield,
};

/** The colour a profile colour draws in for the current scheme; `none` is muted. */
export function useAgentProfileColorValue(color: AgentProfileColor): string {
  const { colorScheme } = useThemeObject();
  return color === "none" ? "var(--muted-foreground)" : identityForeground(color, colorScheme);
}

/**
 * How a profile is drawn everywhere it appears — settings roster, model picker,
 * drawer/sheet header, and the picker grid's own cells. When no custom icon is
 * chosen and a provider is known, it falls back to that provider's mark instead
 * of repeating identical generic stars across every row.
 */
export function AgentProfileGlyph({
  icon,
  color,
  provider,
  serverId,
  size = ICON_SIZE.md,
}: {
  icon?: string | undefined;
  color?: string | undefined;
  provider?: string | undefined;
  serverId?: string | null | undefined;
  size?: number;
}) {
  const iconKey = resolveAgentProfileIconKey(icon);
  const colorValue = useAgentProfileColorValue(resolveAgentProfileColor(color));
  if (iconKey) {
    const Icon = ICONS[iconKey];
    return <Icon size={size} color={colorValue} />;
  }
  const trimmedProvider = provider?.trim();
  if (trimmedProvider) {
    const ProviderIcon = getProviderIcon(trimmedProvider, serverId);
    return <ProviderIcon size={size} color={colorValue} />;
  }
  return <Star size={size} color={colorValue} />;
}
