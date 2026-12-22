import { useTranslation } from "react-i18next";
import { ExternalLink } from "lucide-react";
import type { AcpProviderCatalogEntry } from "@/settings/acp-provider-catalog";
import { Button } from "@/ui/button";

export function ProviderCatalogInstructionLinks({
  entry,
  className,
}: {
  entry: Pick<AcpProviderCatalogEntry, "title" | "installLink" | "updateLink">;
  className?: string;
}) {
  const { t } = useTranslation();
  return (
    <div className={className ?? "flex flex-wrap gap-2"}>
      <Button variant="link" size="xs" asChild>
        <a
          href={entry.installLink}
          target="_blank"
          rel="noreferrer"
          aria-label={t("settings.providers.catalog.installInstructionsFor", {
            provider: entry.title,
          })}
        >
          {t("settings.providers.catalog.installInstructions")}
          <ExternalLink data-icon="inline-end" />
        </a>
      </Button>
      {entry.updateLink ? (
        <Button variant="link" size="xs" asChild>
          <a
            href={entry.updateLink}
            target="_blank"
            rel="noreferrer"
            aria-label={t("settings.providers.catalog.updateInstructionsFor", {
              provider: entry.title,
            })}
          >
            {t("settings.providers.catalog.updateInstructions")}
            <ExternalLink data-icon="inline-end" />
          </a>
        </Button>
      ) : null}
    </div>
  );
}
