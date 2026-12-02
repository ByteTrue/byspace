import { SidebarGroupLabel } from "@/ui/sidebar";
import { useCallback } from "react";
import { Import, Plus } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useSidebarViewStore } from "@/sidebar/view-store";
import { Button } from "@/ui/button";
import { Skeleton } from "@/ui/skeleton";

export function PinnedSectionHeader() {
  const { t } = useTranslation();
  return (
    <SidebarGroupLabel data-testid="sidebar-pinned-section-header">
      {t("sidebar.pinned.title")}
    </SidebarGroupLabel>
  );
}

export function SidebarWorkspacesEmptyState({ onNewWorkspace }: { onNewWorkspace?: () => void }) {
  const { t } = useTranslation();
  return (
    <div
      className="flex flex-col items-start gap-1 px-4 py-3"
      data-testid="sidebar-workspaces-empty-state"
    >
      <p className="text-sm font-medium">{t("sidebar.workspacesEmpty.title")}</p>
      <Button
        variant="ghost"
        size="sm"
        className="-ml-2"
        onClick={onNewWorkspace}
        data-testid="sidebar-empty-new-workspace"
      >
        <Plus />
        {t("sidebar.actions.newWorkspace")}
      </Button>
    </div>
  );
}

export function SidebarFilterEmptyState() {
  const { t } = useTranslation();
  const clearProjectFilters = useSidebarViewStore((state) => state.clearProjectFilters);
  const clearLabelFilter = useSidebarViewStore((state) => state.clearLabelFilter);
  const clearFilters = useCallback(() => {
    clearProjectFilters();
    clearLabelFilter();
  }, [clearLabelFilter, clearProjectFilters]);
  return (
    <div className="flex flex-col items-start gap-1 px-4 py-3">
      <p className="text-sm font-medium">{t("sidebar.filterEmpty.title")}</p>
      <p className="text-xs text-muted-foreground">{t("sidebar.filterEmpty.description")}</p>
      <Button variant="ghost" size="sm" className="-ml-2" onClick={clearFilters}>
        {t("sidebar.filterEmpty.clear")}
      </Button>
    </div>
  );
}

export function SidebarProjectEmptyState({
  onAddProject,
  onImportSession,
}: {
  onAddProject?: () => void;
  onImportSession?: () => void;
}) {
  const { t } = useTranslation();
  return (
    <div
      className="flex flex-col items-start gap-0.5 px-2 py-2"
      data-testid="sidebar-project-empty-state"
    >
      <Button variant="ghost" size="sm" onClick={onAddProject}>
        <Plus />
        {t("sidebar.actions.addProject")}
      </Button>
      <Button variant="ghost" size="sm" onClick={onImportSession}>
        <Import />
        {t("importSession.title")}
      </Button>
    </div>
  );
}

const SKELETON_SECTIONS = [
  { key: "first", style: { opacity: 1 } },
  { key: "second", style: { opacity: 0.7 } },
  { key: "third", style: { opacity: 0.45 } },
];

/** First-load placeholder: three fading project groups (the Expo app's SidebarAgentListSkeleton). */
export function SidebarListSkeleton() {
  return (
    <div className="flex flex-col gap-4 px-4 py-2" data-testid="sidebar-agent-list-skeleton">
      {SKELETON_SECTIONS.map((section) => (
        <div key={section.key} className="flex flex-col gap-2" style={section.style}>
          <Skeleton className="h-4 w-28" />
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-4 w-4/5" />
        </div>
      ))}
    </div>
  );
}
