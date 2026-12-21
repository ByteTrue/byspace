import { createAssistantMarkdownParser } from "@/agent-stream/markdown-parser";

const markdownBlockParser = createAssistantMarkdownParser({ linkify: false });

export function splitMarkdownBlocks(text: string): string[] {
  if (text.length === 0) {
    return [];
  }

  const blocks: string[] = [];
  let currentLines: string[] = [];
  let sawBlockSeparator = false;
  const lines = text.split("\n");
  const structuralBlankLines = getStructuralBlankLines(text, lines);

  for (const [index, line] of lines.entries()) {
    const isBlankLine = line.trim().length === 0;

    if (isBlankLine && structuralBlankLines.has(index)) {
      currentLines.push(line);
      continue;
    }

    if (isBlankLine) {
      if (currentLines.length > 0) {
        sawBlockSeparator = true;
      }
      continue;
    }

    if (sawBlockSeparator) {
      blocks.push(currentLines.join("\n"));
      currentLines = [];
      sawBlockSeparator = false;
    }

    currentLines.push(line);
  }

  if (currentLines.length > 0) {
    blocks.push(currentLines.join("\n"));
  }

  return blocks.filter((block) => block.length > 0);
}

function getStructuralBlankLines(text: string, lines: string[]): Set<number> {
  const blankLines = new Set<number>();
  const tokens = markdownBlockParser.parse(text, {});
  let imageParagraphEnd: number | null = null;
  for (const [tokenIndex, token] of tokens.entries()) {
    if (token.level !== 0 || !token.map) {
      continue;
    }
    const [start, end] = token.map;
    const inline = token.type === "paragraph_open" ? tokens[tokenIndex + 1] : undefined;
    // Keep a run in one measured block, even while the next image is still streaming.
    if (imageParagraphEnd !== null && inline?.content.startsWith("![")) {
      for (let line = imageParagraphEnd; line < start; line++) {
        if (!lines[line]?.trim()) blankLines.add(line);
      }
    }
    imageParagraphEnd = inline?.children?.at(-1)?.type === "image" ? end : null;
    for (let index = start; index < end - 1; index += 1) {
      if (lines[index]?.trim().length === 0) {
        blankLines.add(index);
      }
    }
  }
  return blankLines;
}
