import {
  createAssistantMarkdownParser,
  parseAssistantMarkdownBlock,
} from "@/agent-stream/markdown-parser";
import { capAssistantMessageForRender } from "@/agent-stream/message-render-limit";
import type { AgentTimelineSearchTextPayload } from "@/daemon/daemon-connection";
import type { MarkdownAstNode } from "@/markdown/ast";
import { getMarkdownFenceLanguage } from "@/markdown/fence/language";
import { splitMarkdownBlocks } from "@/panels/split-markdown-blocks";

export type SearchTextRow = AgentTimelineSearchTextPayload["rows"][number];
const blockTags = ["p", "pre", "li", "td", "th", "h1", "h2", "h3", "h4", "h5", "h6"];
const blockSelector = blockTags
  .flatMap((tag) => [tag, `[data-byspace-markdown-tag="${tag}"]`])
  .join(",");
const ignored = "button,[aria-hidden=true],[data-byspace-markdown-ignore=true]";
const parser = createAssistantMarkdownParser();

export function matchPattern(query: string): RegExp {
  return new RegExp(
    query
      .trim()
      .split(/\s+/u)
      .map((word) => word.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"))
      .join("\\s+"),
    "giu",
  );
}

function markdownRuns(nodes: MarkdownAstNode[]): string[] {
  const runs: string[] = [];
  let text = "";
  const finish = () => {
    if (text) runs.push(text);
    text = "";
  };
  const visit = (node: MarkdownAstNode) => {
    switch (node.type) {
      case "text":
      case "code_inline":
        text += node.content;
        return;
      case "softbreak":
      case "hardbreak":
        text += "\n";
        return;
      case "image":
      case "image_row":
        return;
      case "fence":
      case "code_block":
        finish();
        if (getMarkdownFenceLanguage(node.sourceInfo) !== "mermaid") runs.push(node.content);
        return;
    }
    if (node.block) finish();
    node.children.forEach(visit);
    if (node.block) finish();
  };
  nodes.forEach(visit);
  finish();
  return runs;
}

export function countMatches(row: SearchTextRow, pattern: RegExp): number {
  const runs =
    row.kind === "assistant_message"
      ? splitMarkdownBlocks(capAssistantMessageForRender(row.text).text).flatMap((block) =>
          markdownRuns(parseAssistantMarkdownBlock(block, parser)),
        )
      : [row.text];
  return runs.reduce((total, text) => total + Array.from(text.matchAll(pattern)).length, 0);
}

interface TextRun {
  block: Element;
  text: string;
  nodes: { node: Text; offset: number }[];
}

function renderedRuns(content: HTMLElement): TextRun[] {
  const runs: TextRun[] = [];
  let current: TextRun | undefined;
  const walker = document.createTreeWalker(
    content,
    NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT,
    {
      acceptNode(node) {
        return node instanceof Element && node.matches(ignored)
          ? NodeFilter.FILTER_REJECT
          : NodeFilter.FILTER_ACCEPT;
      },
    },
  );
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    if (node instanceof Element) {
      if (node.matches(blockSelector)) current = undefined;
      if (node.matches("br,[data-byspace-markdown-tag=br]") && current) current.text += "\n";
      continue;
    }
    if (!(node instanceof Text) || !node.length) continue;
    const block = node.parentElement?.closest(blockSelector) ?? content;
    if (current?.block !== block) {
      current = { block, text: "", nodes: [] };
      runs.push(current);
    }
    current.nodes.push({ node, offset: current.text.length });
    current.text += node.data;
  }
  return runs;
}

const searchableContent: Record<SearchTextRow["kind"], string> = {
  assistant_message: ".markdown-assistant",
  user_message: '[data-testid="user-message"] [data-slot="bubble-content"]',
  reasoning: '[data-testid="thinking-detail-scroll"] p',
};

export function renderedMatch(
  row: HTMLElement,
  kind: SearchTextRow["kind"],
  pattern: RegExp,
  occurrence: number,
): Range | null {
  for (const content of row.querySelectorAll<HTMLElement>(searchableContent[kind])) {
    for (const run of renderedRuns(content)) {
      for (const hit of run.text.matchAll(pattern)) {
        if (occurrence-- !== 0) continue;
        const start = hit.index;
        const end = start + hit[0].length - 1;
        const first = run.nodes.find(
          ({ node, offset }) => start >= offset && start < offset + node.length,
        );
        const last = run.nodes.find(
          ({ node, offset }) => end >= offset && end < offset + node.length,
        );
        if (!first || !last) return null;
        const range = document.createRange();
        range.setStart(first.node, start - first.offset);
        range.setEnd(last.node, end - last.offset + 1);
        return range;
      }
    }
  }
  return null;
}
