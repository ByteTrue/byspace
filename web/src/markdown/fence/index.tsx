// Port of archive/expo-app:packages/app/src/components/markdown/fence/index.tsx: mermaid fences draw the
// diagram, every other fence is a highlighted code block.
import { HighlightedCodeBlock } from "@/markdown/highlighted-code-block";
import { getMarkdownFenceLanguage } from "@/markdown/fence/language";
import { MermaidFenceHost } from "@/markdown/fence/mermaid/host";
import type { MarkdownPhase } from "@/markdown/fence/types";

export function MarkdownFenceBlock({
  code,
  info,
  phase,
}: {
  code: string;
  info: string | null | undefined;
  phase: MarkdownPhase;
}) {
  const language = getMarkdownFenceLanguage(info);
  if (language === "mermaid") return <MermaidFenceHost code={code} phase={phase} />;
  return <HighlightedCodeBlock code={code} language={language} />;
}
