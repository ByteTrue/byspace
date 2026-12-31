import { getAlternativePages } from "~/data/alternative-pages";
import { AGENT_PAGES, getAgentPage } from "~/data/agent-pages";
import { sourceUrl } from "~/downloads";
import { type Doc, getDocsInSidebarOrder } from "~/docs";
import { getTranslator, type Locale, localizePath, withLocalePrefix } from "~/i18n";

interface LlmsCopy {
  preamble: string;
  docs: string;
  alternatives: string;
  agents: string;
  optional: string;
  /** Pages under "Optional", by language-neutral path. */
  pages: { path: string; title: string; description: string }[];
}

const COPY: Record<Locale, LlmsCopy> = {
  en: {
    preamble: `# BySpace

> Local Windows x64 evaluation build based on PASEO, licensed under Apache-2.0.

Build from source and keep the licenses and manifest alongside byspace.exe. Microsoft Edge WebView2 Runtime is required. No public installer, upgrade channel or mobile release is verified. The reference sections below include upstream documentation. They do not establish BySpace feature availability.
`,
    docs: "Documentation",
    alternatives: "Upstream comparisons",
    agents: "Provider references",
    optional: "Local build and source",
    pages: [
      {
        path: "/download",
        title: "Windows build guide",
        description: "Local evaluation requirements.",
      },
      {
        path: "/docs/installation",
        title: "Build instructions",
        description: "Build and verify the portable folder.",
      },
      { path: sourceUrl, title: "GitHub", description: "BySpace source and issues." },
    ],
  },
  "zh-CN": {
    preamble: `# BySpace

> 基于 PASEO 的 Windows x64 本地评估版，采用 Apache-2.0 许可。

请从源码构建，并将许可证和清单与 byspace.exe 一起保留。运行需要 Microsoft Edge WebView2。目前未核实公开安装包、升级渠道或移动版发行。下列参考资料含上游文档，不能据此判断 BySpace 的实际支持情况。
`,
    docs: "文档",
    alternatives: "上游对比资料",
    agents: "提供商参考资料",
    optional: "本机构建与源码",
    pages: [
      { path: "/download", title: "Windows 构建指南", description: "本地评估环境要求。" },
      { path: "/docs/installation", title: "构建说明", description: "构建并核对便携包。" },
      { path: sourceUrl, title: "GitHub", description: "BySpace 源码与问题跟踪。" },
    ],
  },
};

function docLine(doc: Doc, locale: Locale): string {
  const url = `${withLocalePrefix(doc.href, locale)}.md`;
  const description = doc.frontmatter.description?.trim();
  const suffix = description ? `: ${description}` : "";
  return `- [${doc.frontmatter.title}](${url})${suffix}`;
}

function agentLine(agent: (typeof AGENT_PAGES)[number], locale: Locale): string {
  const page = getAgentPage(agent.slug, getTranslator(locale));
  return `- [${page.name}](${localizePath(`/${page.slug}`, locale)}): ${page.subtitle}`;
}

function alternativeLine(
  page: ReturnType<typeof getAlternativePages>[number],
  locale: Locale,
): string {
  const description = page.description.trim();
  const suffix = description ? `: ${description}` : "";
  return `- [${page.title}](${localizePath(page.href, locale)})${suffix}`;
}

/** The site index for language models, in a language: `/llms.txt` or `/zh-CN/llms.txt`. */
export function buildLlmsTxt(locale: Locale): string {
  const copy = COPY[locale];
  const docs = getDocsInSidebarOrder(locale)
    .map((doc) => docLine(doc, locale))
    .join("\n");
  const alternatives = getAlternativePages(locale)
    .map((page) => alternativeLine(page, locale))
    .join("\n");
  const agents = AGENT_PAGES.map((agent) => agentLine(agent, locale)).join("\n");
  const pages = copy.pages
    .map((page) => `- [${page.title}](${localizePath(page.path, locale)}): ${page.description}`)
    .join("\n");

  return `${copy.preamble}
## ${copy.docs}

${docs}

## ${copy.alternatives}

${alternatives}

## ${copy.agents}

${agents}

## ${copy.optional}

${pages}
`;
}
