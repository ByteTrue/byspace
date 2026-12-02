# Asymmetric flat sidebar without collapsing

Separating `Project` and `Status` into two switchable sidebar modes forced a bad trade-off across many projects and worktrees: `Project` mode buried urgent branches in long lists and required manual sorting, while `Status` mode dumped every idle branch into one flat `Done` list and dropped project structure. We now use one unified, non-collapsible sidebar layout: fixed Chief and Pinned rows at top, live Status buckets (`Needs input`, `Failed`, `Ready to review`, `Working`) above, and always-expanded lightweight Project blocks below for `Done` branches only, hiding projects with no idle branches to display.

## Considered Options

- **Keep `Status | Project` mode switch with Status as default**: Still forces switching modes to browse idle branches by project and dumps `Done` workspaces into one cross-project list.
- **Collapsible Project headers and a collapsed "Other projects" footer**: Collapsing forces repetitive clicking and misclicks while scanning across projects; all sidebar sections stay permanently expanded instead.
- **Left Project icon rail + global Inbox**: Solves multi-project scaling well, but widens the desktop shell and splits compact/mobile navigation into a second chrome pattern.

## Consequences

- `SortProjectsButton`, the `Grouping` (`project | status`) switch, `Title source`, `Show → Branch`, and `Show → Project` are removed.
- Empty projects (0 active Workspaces) and projects whose workspaces are all currently in the top active Status zone do not render empty rows in the sidebar; they remain reachable through `+ New workspace` and Settings → Projects.
- Bottom `Done` Project blocks preserve manual drag order for Projects, while ordering branches inside each Project automatically (`local_checkout` first if present, then worktrees by most recent activity).
