import { useCallback } from "react";
import { ChevronUp, ChevronDown, FileText } from "lucide-react";
import { useTranslation } from "react-i18next";
import { CompactReviewRecipients } from "@/review/compact-recipients";
import { Button } from "@/ui/button";
import type { DiffFileSection, WorkingDiffMode } from "./types";

interface CompactNavigationProps {
  files: readonly DiffFileSection[];
  index: number;
  mode: WorkingDiffMode;
  onJump: (file: DiffFileSection) => void;
}

export function CompactNavigation({ files, index, mode, onJump }: CompactNavigationProps) {
  const { t } = useTranslation();
  const file = files[index];
  const previous = useCallback(() => {
    const target = files[index - 1];
    if (target) onJump(target);
  }, [files, index, onJump]);
  const next = useCallback(() => {
    const target = files[index + 1];
    if (target) onJump(target);
  }, [files, index, onJump]);
  const open = useCallback(() => {
    if (file) mode.onOpenFile?.(file.path);
  }, [mode, file]);
  if (!file) return null;
  const workspace = mode.workspaceFileDragScope;
  const name = file.path.split("/").at(-1);
  const editing = Boolean(mode.reviewActions?.editor);
  return (
    <div className="flex shrink-0 items-center gap-1 border-b px-2 py-1">
      <Button
        variant="ghost"
        size="icon-lg"
        disabled={index === 0 || editing}
        aria-label={t("workspace.git.diff.previousFile")}
        onClick={previous}
      >
        <ChevronUp />
      </Button>
      <span className="text-xs tabular-nums text-muted-foreground">
        {index + 1}/{files.length}
      </span>
      <Button
        variant="ghost"
        size="icon-lg"
        disabled={index === files.length - 1 || editing}
        aria-label={t("workspace.git.diff.nextFile")}
        onClick={next}
      >
        <ChevronDown />
      </Button>
      <Button
        variant="ghost"
        size="lg"
        className="min-w-0 flex-1 justify-start px-2"
        disabled={!mode.onOpenFile || file.file.isDeleted || editing}
        aria-label={t("workspace.git.diff.openPath", { path: file.path })}
        onClick={open}
      >
        <FileText />
        <span className="truncate">{name}</span>
      </Button>
      {workspace && mode.reviewAttachment ? (
        <CompactReviewRecipients {...workspace} batch={mode.reviewAttachment} disabled={editing} />
      ) : null}
    </div>
  );
}
