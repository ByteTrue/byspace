import { useTranslation } from "react-i18next";
import { Button } from "@/ui/button";

export function WorkspaceArchivedToast({
  count,
  message,
  onUndo,
}: {
  count: number;
  message?: string;
  onUndo: () => void;
}) {
  const { t } = useTranslation();
  const label =
    count === 1
      ? t("sidebar.workspace.toasts.archived")
      : t("sidebar.workspace.toasts.archivedCount", { count });
  return (
    <div className="flex items-center gap-3">
      <div className="min-w-0 whitespace-pre-wrap">
        {label}
        {message ? `\n${message}` : ""}
      </div>
      <Button variant="outline" size="sm" onClick={onUndo}>
        {t("sidebar.workspace.toasts.undoArchive")}
      </Button>
    </div>
  );
}
