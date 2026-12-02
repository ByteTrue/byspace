import { useMemo } from "react";
import { ChevronRight } from "lucide-react";
import { SPACING } from "@/styles/theme";

export const WORKSPACE_TREE_ROW_HEIGHT = 28;
export const WORKSPACE_TREE_ICON_SIZE = 16;
export const WORKSPACE_TREE_ICON_LABEL_GAP = SPACING[2];
/** Aligns the right-hand glyph column across the pane toolbar and the tree rows below it. */
export const WORKSPACE_PANE_TRAILING_GLYPH_RAIL = SPACING[3];

export const TREE_BASE_PADDING_LEFT = SPACING[3];
export const TREE_INDENT_PER_LEVEL = SPACING[4];

export function treeRowPaddingLeft(depth: number): number {
  return TREE_BASE_PADDING_LEFT + depth * TREE_INDENT_PER_LEVEL;
}

/**
 * X-offsets for a nested row's vertical indent guides: one 1px line per ancestor level, centred
 * under that level's 16px disclosure chevron.
 */
export function treeIndentGuideOffsets(depth: number): number[] {
  const halfChevron = WORKSPACE_TREE_ICON_SIZE / 2 - 0.5;
  return Array.from({ length: depth }, (_, level) => treeRowPaddingLeft(level) + halfChevron);
}

function TreeIndentGuideLine({ left }: { left: number }) {
  const style = useMemo(() => ({ left }), [left]);
  return (
    <span
      data-testid="tree-indent-guide"
      style={style}
      className="pointer-events-none absolute inset-y-0 w-px bg-border/50"
    />
  );
}

export function TreeIndentGuides({ depth }: { depth: number }) {
  if (depth <= 0) return null;
  return (
    <>
      {treeIndentGuideOffsets(depth).map((left) => (
        <TreeIndentGuideLine key={left} left={left} />
      ))}
    </>
  );
}

/**
 * Class recipes for rows in the workspace explorer trees (Files and Changes).
 * Mirrors archive/expo-app:packages/app/src/components/tree-primitives.tsx:
 * height 28, horizontal padding 12, gap 8, sidebarAccent hover/active,
 * foregroundMuted name at rest and foreground on hover.
 */
export const workspaceTreeRowClassNames = {
  row: "group/tree-row relative flex h-7 items-center gap-2 pr-3 pl-3 select-none",
  hoverable: "hover:bg-sidebar-accent active:bg-sidebar-accent",
  active: "bg-sidebar-accent",
  name: "text-muted-foreground group-hover/tree-row:text-foreground",
} as const;

export function TreeChevron({ expanded }: { expanded: boolean }) {
  return (
    <ChevronRight
      size={WORKSPACE_TREE_ICON_SIZE}
      className={expanded ? "rotate-90 text-muted-foreground" : "text-muted-foreground"}
    />
  );
}
