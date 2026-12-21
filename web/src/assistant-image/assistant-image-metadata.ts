import {
  createAssistantMarkdownParser,
  parseAssistantMarkdownBlock,
} from "@/agent-stream/markdown-parser";
import type { MarkdownAstNode } from "@/markdown/ast";
import { MAX_CONTENT_WIDTH } from "@/constants/layout";
import { resolveAssistantImageSource } from "@/assistant-image/assistant-image-source";
import { createImageSourceCacheKey } from "@/attachments/utils";

export interface AssistantImageMetadata {
  width: number;
  height: number;
  aspectRatio: number;
}

const assistantImageMetadataCache = new Map<string, AssistantImageMetadata>();
interface ParsedAssistantImages {
  groups: string[][];
  hasNonImageText: boolean;
}

const assistantImageParseCache = new Map<string, ParsedAssistantImages>();
const ASSISTANT_IMAGE_METADATA_CACHE_LIMIT = 500;
const ASSISTANT_IMAGE_PARSE_CACHE_LIMIT = 500;

const imageParser = createAssistantMarkdownParser();
const THUMBNAIL_MAX_WIDTH = 240;
const THUMBNAIL_MAX_HEIGHT = 160;
const THUMBNAIL_MIN_SIZE = 40;
export const GROUPED_THUMBNAIL_SIZE = { width: 160, height: 120 };
const THUMBNAIL_GAP = 8;
const THUMBNAILS_PER_ROW = Math.floor(
  MAX_CONTENT_WIDTH / (GROUPED_THUMBNAIL_SIZE.width + THUMBNAIL_GAP),
);
const ASSISTANT_IMAGE_BLOCK_GAP = 24;
const ASSISTANT_MESSAGE_BASE_HEIGHT = 96;
const ASSISTANT_MESSAGE_MIN_HEIGHT = 220;
const ASSISTANT_MESSAGE_IMAGE_ONLY_BASE_HEIGHT = 40;

function touchCacheEntry<K, V>(cache: Map<K, V>, key: K, value: V, limit: number): void {
  cache.delete(key);
  cache.set(key, value);
  if (cache.size <= limit) {
    return;
  }
  const oldestKey = cache.keys().next().value;
  if (oldestKey !== undefined) {
    cache.delete(oldestKey);
  }
}

export function assistantThumbnailSize(aspectRatio: number | null) {
  if (!aspectRatio) return { width: THUMBNAIL_MAX_WIDTH, height: THUMBNAIL_MAX_HEIGHT };
  return {
    width: Math.max(
      THUMBNAIL_MIN_SIZE,
      Math.min(THUMBNAIL_MAX_WIDTH, THUMBNAIL_MAX_HEIGHT * aspectRatio),
    ),
    height: Math.max(
      THUMBNAIL_MIN_SIZE,
      Math.min(THUMBNAIL_MAX_HEIGHT, THUMBNAIL_MAX_WIDTH / aspectRatio),
    ),
  };
}

function parseAssistantImageMarkdown(markdown: string): ParsedAssistantImages {
  const groups: string[][] = [];
  let hasNonImageText = false;
  function visit(node: MarkdownAstNode) {
    if (node.type === "image_row") {
      groups.push(node.children.map((image) => image.attributes.src));
    } else if (node.type === "image") {
      groups.push([node.attributes.src]);
    } else {
      if (node.content.trim()) hasNonImageText = true;
      node.children.forEach(visit);
    }
  }
  parseAssistantMarkdownBlock(markdown, imageParser).forEach(visit);
  return { groups, hasNonImageText };
}

function createSourceAliasKey(source: string): string {
  return `source:${createImageSourceCacheKey(source)}`;
}

function createResolutionKey(input: {
  source: string;
  workspaceRoot?: string;
  serverId?: string;
}): string | null {
  const resolution = resolveAssistantImageSource({
    source: input.source,
    workspaceRoot: input.workspaceRoot,
  });
  if (!resolution) {
    return null;
  }
  if (resolution.kind === "direct") {
    return `direct:${createImageSourceCacheKey(resolution.uri)}`;
  }
  return `file:${input.serverId ?? "unknown-server"}:${resolution.cwd}:${resolution.path}`;
}

function getAssistantImageMetadataKeys(input: {
  source: string;
  workspaceRoot?: string;
  serverId?: string;
}): string[] {
  const source = input.source.trim();
  if (!source) {
    return [];
  }

  const keys = [createSourceAliasKey(source)];
  const resolutionKey = createResolutionKey(input);
  if (resolutionKey) {
    keys.unshift(resolutionKey);
  }
  return [...new Set(keys)];
}

export function getAssistantImageMetadata(input: {
  source: string;
  workspaceRoot?: string;
  serverId?: string;
}): AssistantImageMetadata | null {
  for (const key of getAssistantImageMetadataKeys(input)) {
    const metadata = assistantImageMetadataCache.get(key);
    if (metadata) {
      touchCacheEntry(
        assistantImageMetadataCache,
        key,
        metadata,
        ASSISTANT_IMAGE_METADATA_CACHE_LIMIT,
      );
      return metadata;
    }
  }
  return null;
}

export function setAssistantImageMetadata(
  input: {
    source: string;
    workspaceRoot?: string;
    serverId?: string;
  },
  dimensions: { width: number; height: number },
): AssistantImageMetadata | null {
  const { width, height } = dimensions;
  if (!Number.isFinite(width) || !Number.isFinite(height) || width <= 0 || height <= 0) {
    return null;
  }

  const metadata: AssistantImageMetadata = {
    width,
    height,
    aspectRatio: width / height,
  };

  for (const key of getAssistantImageMetadataKeys(input)) {
    touchCacheEntry(
      assistantImageMetadataCache,
      key,
      metadata,
      ASSISTANT_IMAGE_METADATA_CACHE_LIMIT,
    );
  }

  return metadata;
}

function getParsedImages(markdown: string): ParsedAssistantImages {
  const shouldCacheParse = !/data:image\//i.test(markdown);
  const cachedParse = shouldCacheParse ? assistantImageParseCache.get(markdown) : undefined;
  if (cachedParse) {
    touchCacheEntry(
      assistantImageParseCache,
      markdown,
      cachedParse,
      ASSISTANT_IMAGE_PARSE_CACHE_LIMIT,
    );
    return cachedParse;
  }

  const parsed = parseAssistantImageMarkdown(markdown);
  if (shouldCacheParse) {
    touchCacheEntry(assistantImageParseCache, markdown, parsed, ASSISTANT_IMAGE_PARSE_CACHE_LIMIT);
  }
  return parsed;
}

export function extractAssistantImageSources(markdown: string): string[] {
  return getParsedImages(markdown).groups.flat();
}

export function estimateAssistantMessageHeightFromCache(markdown: string): number | null {
  if (!markdown.includes("![")) return null;
  const parsed = getParsedImages(markdown);
  const knownHeights: number[] = [];
  for (const group of parsed.groups) {
    if (group.length > 1) {
      const rows = Math.ceil(group.length / THUMBNAILS_PER_ROW);
      knownHeights.push(rows * GROUPED_THUMBNAIL_SIZE.height + (rows - 1) * THUMBNAIL_GAP);
    } else {
      const metadata = getAssistantImageMetadata({ source: group[0] });
      if (metadata)
        knownHeights.push(Math.round(assistantThumbnailSize(metadata.aspectRatio).height));
    }
  }

  if (knownHeights.length === 0) {
    return null;
  }

  const baseHeight = parsed.hasNonImageText
    ? ASSISTANT_MESSAGE_BASE_HEIGHT
    : ASSISTANT_MESSAGE_IMAGE_ONLY_BASE_HEIGHT;

  const estimatedHeight =
    baseHeight +
    knownHeights.reduce((sum, height) => sum + height, 0) +
    ASSISTANT_IMAGE_BLOCK_GAP * knownHeights.length;

  return Math.max(ASSISTANT_MESSAGE_MIN_HEIGHT, estimatedHeight);
}

export function clearAssistantImageMetadataCache(): void {
  assistantImageMetadataCache.clear();
  assistantImageParseCache.clear();
}
