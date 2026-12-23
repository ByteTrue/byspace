import { useTranslation } from "react-i18next";
import { ArrowRightLeft } from "lucide-react";
import { z } from "zod";
import type { StreamItem } from "@/types/stream";

const detailsSchema = z.object({ fromProvider: z.string(), toProvider: z.string() });

export function ProviderSwitchMarker({ details, content }: { details: unknown; content: string }) {
  const { t } = useTranslation();
  const parsed = detailsSchema.safeParse(details);
  const label = parsed.success
    ? t("providerSwitch.marker", { from: parsed.data.fromProvider, to: parsed.data.toProvider })
    : content;
  return (
    <div
      className="my-4 flex items-center gap-2 text-xs text-muted-foreground"
      data-testid="provider-switch-marker"
    >
      <ArrowRightLeft size={16} />
      <span>{label}</span>
    </div>
  );
}

// Native rewind cannot cross into a different provider's session. The daemon
// enforces this even if the boundary is outside the client's loaded window.
export function previousProviderMessageIds(items: readonly StreamItem[]): ReadonlySet<string> {
  const boundary = items.findLastIndex(
    (item) => item.kind === "custom_message" && item.customType === "byspace-provider-switch",
  );
  const ids = new Set<string>();
  for (let i = 0; i < boundary; i++) if (items[i].kind === "user_message") ids.add(items[i].id);
  return ids;
}
