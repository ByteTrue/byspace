import { windowsGuide } from "~/downloads";
import { useLocale, useLocalizePath } from "~/i18n";

export const PRIMARY_CTA_CLASS =
  "inline-flex items-center justify-center gap-2 rounded-lg bg-foreground px-4 py-2.5 text-sm font-medium text-background hover:bg-foreground/90 transition-colors";

export function DownloadActions({ align = "left" }: { align?: "left" | "center" }) {
  const localize = useLocalizePath();
  const guide = windowsGuide(useLocale());
  return (
    <div className={align === "center" ? "text-center" : "text-left"}>
      <a href={localize("/download")} className={PRIMARY_CTA_CLASS}>
        {guide.title}
      </a>
    </div>
  );
}
