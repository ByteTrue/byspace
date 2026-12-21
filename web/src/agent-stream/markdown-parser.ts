import type MarkdownIt from "markdown-it";
import { parseMarkdownAst, type MarkdownAstNode } from "@/markdown/ast";
import { createMarkdownParser } from "@/markdown/parser";

export function createAssistantMarkdownParser({ linkify = true } = {}): MarkdownIt {
  const parser = createMarkdownParser({ linkify });
  const defaultValidateLink = parser.validateLink.bind(parser);

  // Assistant messages are the only surface allowed to link into the
  // filesystem. Every other parser keeps markdown-it's stricter default.
  parser.validateLink = (url: string) =>
    url.trim().toLowerCase().startsWith("file://") || defaultValidateLink(url);

  return parser;
}

function isImageSeparator(node: MarkdownAstNode): boolean {
  return (
    node.type === "softbreak" ||
    node.type === "hardbreak" ||
    (node.type === "text" && !node.content.trim())
  );
}

function groupImageRuns(children: MarkdownAstNode[]): MarkdownAstNode[] {
  const grouped: MarkdownAstNode[] = [];
  for (let index = 0; index < children.length; index++) {
    const child = children[index];
    if (child.type !== "image") {
      grouped.push(child);
      continue;
    }
    const images = [child];
    for (let next = index + 1; next < children.length; next++) {
      const sibling = children[next];
      if (isImageSeparator(sibling)) continue;
      if (sibling.type !== "image") break;
      images.push(sibling);
      index = next;
    }
    grouped.push({ ...child, type: "image_row", children: images });
  }
  return grouped;
}

function groupImageParagraphs(nodes: MarkdownAstNode[]): MarkdownAstNode[] {
  const blocks: MarkdownAstNode[] = [];
  for (const node of nodes) {
    if (node.children.length) {
      node.children = groupImageParagraphs(node.children);
      if (node.type === "paragraph" || node.type === "list_item") {
        node.children = groupImageRuns(node.children);
      }
    }
    const previous = blocks.at(-1);
    if (previous?.type === "paragraph" && node.type === "paragraph") {
      const last = previous.children.at(-1);
      const first = node.children[0];
      if (last?.type === "image_row" && first?.type === "image_row") {
        last.children.push(...first.children);
        node.children.shift();
        if (!node.children.length) continue;
      }
    }
    blocks.push(node);
  }
  return blocks;
}

/** Group only parsed images, never Markdown examples inside code or ordinary prose. */
export function parseAssistantMarkdownBlock(text: string, parser: MarkdownIt): MarkdownAstNode[] {
  const nodes = parseMarkdownAst(text, parser);
  return text.includes("![") ? groupImageParagraphs(nodes) : nodes;
}
