// Port of archive/expo-app:packages/app/src/screens/workspace/workspace-new-tab-menu.tsx.
import { Fragment, useCallback, useMemo, type ComponentType, type ReactElement } from "react";
import { RecoveryMenu } from "@/workspace-tabs/recovery";
import { Shortcut } from "@/widgets/shortcut";
import { useShortcutKeys } from "@/hooks/use-shortcut-keys";
import type { PaneHost } from "@/panels/panel-manifest";
import type { PanelIconProps } from "@/panels/panel-registry";
import {
  useWorkspaceTabLaunchCatalog,
  type WorkspaceTabLaunchItem,
  type WorkspaceTabLaunchPurpose,
} from "@/workspace-tabs/launcher";
import {
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuShortcut,
} from "@/ui/dropdown-menu";
import { keepFocusElsewhere } from "@/platform/menu-focus";

function LaunchItemIcon({ item }: { item: WorkspaceTabLaunchItem }): ReactElement | null {
  if (item.Icon) {
    const Icon = item.Icon as ComponentType<PanelIconProps>;
    return <Icon size={14} color="currentColor" />;
  }
  return null;
}

function LaunchItemShortcut({ actionId }: { actionId: string }) {
  const keys = useShortcutKeys(actionId);
  return keys ? <Shortcut chord={keys} /> : null;
}

function WorkspaceNewTabMenuItem({
  item,
  paneId,
}: {
  item: WorkspaceTabLaunchItem;
  paneId?: string;
}) {
  const handleSelect = useCallback(() => item.launch({ kind: "open", paneId }), [item, paneId]);
  const leading = useMemo(() => <LaunchItemIcon item={item} />, [item]);
  const trailing = useMemo(
    () =>
      item.shortcutActionId ? <LaunchItemShortcut actionId={item.shortcutActionId} /> : undefined,
    [item.shortcutActionId],
  );
  return (
    <DropdownMenuItem
      data-testid={`workspace-new-tab-menu-${item.id}`}
      disabled={item.disabled}
      onSelect={handleSelect}
    >
      {leading}
      {item.label}
      <DropdownMenuShortcut>{trailing}</DropdownMenuShortcut>
    </DropdownMenuItem>
  );
}

export function WorkspaceNewTabMenuContent({
  purpose,
  host,
  paneId,
}: {
  purpose: WorkspaceTabLaunchPurpose;
  host: PaneHost;
  paneId?: string;
}) {
  const groups = useWorkspaceTabLaunchCatalog({ purpose, host });
  return (
    <DropdownMenuContent
      side="bottom"
      align="start"
      sideOffset={4}
      data-testid="workspace-new-tab-menu"
      className="w-max min-w-[200px]"
      onCloseAutoFocus={keepFocusElsewhere}
    >
      {groups.map((group, index) => (
        <Fragment key={group.id}>
          {index > 0 ? <DropdownMenuSeparator /> : null}
          {group.label ? <DropdownMenuLabel>{group.label}</DropdownMenuLabel> : null}
          {group.items.map((item) => (
            <WorkspaceNewTabMenuItem key={item.id} item={item} paneId={paneId} />
          ))}
          {host === "main" && index === 0 ? (
            <>
              <DropdownMenuSeparator />
              <RecoveryMenu surface="new-tab-menu" />
            </>
          ) : null}
        </Fragment>
      ))}
    </DropdownMenuContent>
  );
}
