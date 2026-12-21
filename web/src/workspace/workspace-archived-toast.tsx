import { useTranslation } from "react-i18next";
import { Button } from "@/ui/button";

export function WorkspaceArchivedToast({
  count,
  uncertain,
  message,
  onUndo,
}: {
  count: number;
  uncertain?: boolean;
  message?: string;
  onUndo: () => void;
}) {
  const { t } = useTranslation();
  const confirmedLabel =
    count === 1
      ? t("sidebar.workspace.toasts.archived")
      : t("sidebar.workspace.toasts.archivedCount", { count });
  return (
    <div className="flex items-center gap-3">
      <div className="min-w-0 whitespace-pre-wrap">
        {uncertain ? t("sidebar.workspace.toasts.archiveUnknown") : confirmedLabel}
        {message ? `\n${message}` : ""}
      </div>
      <Button variant="outline" size="sm" onClick={onUndo}>
        {t("sidebar.workspace.toasts.undoArchive")}
      </Button>
    </div>
  );
}
