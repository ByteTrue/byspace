import { windowsGuide, sourceUrl } from "../downloads";
import type { Locale } from "../i18n/locale";

export function WindowsGuide({ locale }: { locale: Locale }) {
  const guide = windowsGuide(locale);
  return (
    <section className="space-y-6">
      <h1 className="text-3xl font-semibold">{guide.title}</h1>
      <p>{guide.status}</p>
      <p className="text-muted-foreground">{guide.requirements}</p>
      <div className="flex flex-wrap items-center gap-5">
        <a className="rounded-lg bg-foreground px-4 py-3 text-background" href={guide.href}>
          {guide.label}
        </a>
        <a className="underline" href={sourceUrl}>
          ByteTrue/byspace
        </a>
      </div>
    </section>
  );
}
