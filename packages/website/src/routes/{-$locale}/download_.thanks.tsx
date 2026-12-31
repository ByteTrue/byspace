import { createFileRoute } from "@tanstack/react-router";
import { WindowsGuide } from "~/components/download-sections";
import { SiteShell } from "~/components/site-shell";
import { windowsGuide } from "~/downloads";
import { routeLocale, useLocale } from "~/i18n";
import "~/styles.css";

export const Route = createFileRoute("/{-$locale}/download_/thanks")({
  head: ({ params }) => {
    const guide = windowsGuide(routeLocale(params));
    return {
      meta: [{ title: guide.title }, { name: "description", content: guide.status }],
    };
  },
  component: Download,
});

function Download() {
  const locale = useLocale();
  return (
    <SiteShell width="prose" sponsors={false}>
      <WindowsGuide locale={locale} />
    </SiteShell>
  );
}
