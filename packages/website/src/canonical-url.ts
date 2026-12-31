import { getLegacyDocsRedirect } from "~/docs";
import { splitLocalePath, withLocalePrefix } from "~/i18n";

// There is no configured BySpace production origin. Only retired paths
// redirect. Assigning pathname preserves the caller's scheme, host and port.
export function retiredPageRedirect(url: URL): URL | null {
  const { locale, path } = splitLocalePath(url.pathname);
  const alternative = /^\/docs\/alternatives\/(.+?)\/?$/.exec(path);
  const replacement =
    path === "/cloud" || path === "/cloud/"
      ? "/hub"
      : alternative
        ? `/alternatives/${alternative[1]}`
        : getLegacyDocsRedirect(path);
  if (!replacement) return null;

  const target = new URL(url);
  target.pathname = withLocalePrefix(replacement, locale);
  return target;
}
