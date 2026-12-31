import type { Locale } from "./i18n/locale";

export const sourceUrl = "https://github.com/ByteTrue/byspace";

// No verified BySpace release assets. Never build a URL from a tag, cached
// upstream release, visitor platform or a legacy thanks-page query.
export function windowsGuide(locale: Locale) {
  const chinese = locale === "zh-CN";
  return {
    title: chinese ? "BySpace Windows 构建指南" : "Build BySpace for Windows",
    status: chinese
      ? "目前仅提供本地评估构建。尚无已核实的公开安装包或自动更新渠道。"
      : "Local evaluation builds only. No public installer or automatic update channel has been verified.",
    requirements: chinese
      ? "运行需要 Windows x64 和 Microsoft Edge WebView2 运行时。请保留随附的许可证和清单。"
      : "Requires Windows x64 and Microsoft Edge WebView2 Runtime. Keep the included licenses and manifest with the executable.",
    label: chinese ? "查看中文构建说明" : "Read the build instructions",
    href: chinese ? "/zh-CN/docs/installation" : "/docs/installation",
  };
}
