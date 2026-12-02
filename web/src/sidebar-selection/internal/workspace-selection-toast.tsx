import { X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";

export function WorkspaceSelectionToast({
  selectedCount,
  isArchiving,
  onArchive,
  onExit,
}: {
  selectedCount: number;
  isArchiving: boolean;
  onArchive: () => void;
  onExit: () => void;
}) {
  const { t } = useTranslation();
  const exitLabel = t("sidebar.workspace.selection.exit");

  return (
    <div className="flex flex-wrap items-center justify-between gap-3">
      <span
        className="min-w-0 shrink truncate text-sm text-foreground"
        data-testid="workspace-selection-count"
      >
        {t("sidebar.workspace.selection.count", { count: selectedCount })}
      </span>
      <div className="flex items-center gap-1">
        <Button
          size="sm"
          onClick={onArchive}
          disabled={selectedCount === 0 || isArchiving}
          data-testid="workspace-selection-archive"
        >
          {isArchiving ? <Spinner /> : null}
          {t("sidebar.workspace.actions.archive")}
        </Button>
        <Button
          variant="ghost"
          size="icon-sm"
          className="rounded-full text-muted-foreground"
          onClick={onExit}
          disabled={isArchiving}
          aria-label={exitLabel}
          title={exitLabel}
          data-testid="workspace-selection-exit"
        >
          <X className="size-3.5" />
        </Button>
      </div>
    </div>
  );
}
