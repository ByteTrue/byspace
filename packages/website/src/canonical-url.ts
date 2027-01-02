import { getLegacyDocsRedirect } from "~/docs";
import { splitLocalePath, withLocalePrefix } from "~/i18n";

// There is no configured BySpace production origin. Only retired paths
// redirect. Assigning pathname preserves the caller's scheme, host and port.
export function retiredPageRedirect(url: URL): URL | null {
  const { locale, path } = splitLocalePath(url.pathname);
  const alternative = /^\/docs\/alternatives\/(.+?)\/?$/.exec(path);
  let replacement;
  if (path === "/cloud" || path === "/cloud/") replacement = "/hub";
  else if (alternative) replacement = `/alternatives/${alternative[1]}`;
  else replacement = getLegacyDocsRedirect(path);
  if (!replacement) return null;

  const target = new URL(url);
  target.pathname = withLocalePrefix(replacement, locale);
  return target;
}
