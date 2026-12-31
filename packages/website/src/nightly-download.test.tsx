import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { WindowsGuide } from "./components/download-sections";

it.each(["en", "zh-CN"] as const)("renders an honest local build guide in %s", (locale) => {
  const html = renderToStaticMarkup(<WindowsGuide locale={locale} />);
  expect(html).toContain("BySpace");
  expect(html).toContain("WebView2");
  expect(html).toContain(locale === "en" ? "No public installer" : "尚无已核实的公开安装包");
  expect(html).not.toMatch(/Paseo|releases\/download|\.exe|nightly|appstore|play.google/i);
});
