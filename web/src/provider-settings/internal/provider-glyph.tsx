import { useThemeObject } from "@/app/theme-object";
import { SvgXml } from "@/platform/svg-xml";
import { getProviderIcon } from "@/widgets/provider-icons";

export function ProviderGlyph({
  provider,
  serverId,
  iconSvg,
  size = 18,
}: {
  provider: string;
  serverId?: string;
  iconSvg?: string | null;
  size?: number;
}) {
  const theme = useThemeObject();
  if (iconSvg) {
    return (
      <span className="inline-flex shrink-0 items-center justify-center text-foreground">
        <SvgXml xml={iconSvg} width={size} height={size} color="currentColor" />
      </span>
    );
  }
  const Icon = getProviderIcon(provider, serverId);
  return <Icon size={size} color={theme.colors.foreground} />;
}
