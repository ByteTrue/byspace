import type { ActionContext } from "@/actions";
import { GIT_COMMANDS } from "@/git/commands";

interface CoreActionDefinition {
  id: string;
  title: string;
  context?: ActionContext;
}

/**
 * Every action BySpace itself registers. A shortcut, a Command Center row or a
 * button dispatches one of these ids; a mounted surface attaches the handler,
 * and the app shell supplies the `run` for the ones no surface owns.
 */
export const CORE_ACTIONS: readonly CoreActionDefinition[] = [
  // App shell
  { id: "byspace.project.open", title: "Open project" },
  { id: "byspace.workspace.new", title: "New workspace" },
  { id: "byspace.command-center.toggle", title: "Toggle command center" },
  { id: "byspace.command-center.files", title: "Search files" },
  { id: "byspace.command-center.archived", title: "Show archived" },
  { id: "byspace.shortcuts-dialog.toggle", title: "Show keyboard shortcuts" },
  { id: "byspace.settings.toggle", title: "Toggle settings" },
  { id: "byspace.theme.cycle", title: "Cycle theme" },
  { id: "byspace.sidebar.toggle.left", title: "Toggle left sidebar" },
  { id: "byspace.sidebar.toggle.right", title: "Toggle right sidebar", context: "workspace" },
  { id: "byspace.sidebar.toggle.both", title: "Toggle both sidebars" },
  { id: "byspace.workspace.navigate.index", title: "Jump to workspace" },
  { id: "byspace.workspace.previous", title: "Previous workspace" },
  { id: "byspace.workspace.next", title: "Next workspace" },
  { id: "byspace.workspace.switcher.next", title: "Switch to recent workspace" },
  { id: "byspace.workspace.switcher.previous", title: "Switch to recent workspace (reverse)" },
  { id: "byspace.workspace.project.pick", title: "Switch project" },

  // Workspace
  { id: "byspace.workspace.archive", title: "Archive workspace", context: "workspace" },
  { id: "byspace.workspace.archive.undo", title: "Undo archive workspace" },
  { id: "byspace.workspace.pin", title: "Pin chat", context: "workspace" },
  { id: "byspace.workspace.rename", title: "Rename workspace", context: "workspace" },
  { id: "byspace.workspace.setup.show", title: "Show setup", context: "workspace" },
  { id: "byspace.workspace.focus.toggle", title: "Toggle focus mode", context: "workspace" },

  // Git, on the workspace's checkout
  ...GIT_COMMANDS.map(({ id, title }) => ({ id, title, context: "workspace" as const })),

  // Tabs
  { id: "byspace.workspace.tab.menu.open", title: "New tab", context: "workspace" },
  { id: "byspace.workspace.tab.target.agent", title: "New agent", context: "workspace" },
  { id: "byspace.workspace.tab.target.browser", title: "New browser", context: "workspace" },
  { id: "byspace.workspace.tab.target.changes", title: "Changes", context: "workspace" },
  { id: "byspace.workspace.tab.target.files", title: "Files", context: "workspace" },
  { id: "byspace.workspace.terminal.new", title: "New terminal", context: "workspace" },
  { id: "byspace.workspace.tab.close-current", title: "Close current tab", context: "workspace" },
  { id: "byspace.workspace.tab.reopen-closed", title: "Reopen closed tab", context: "workspace" },
  { id: "byspace.workspace.tab.navigate.index", title: "Jump to tab", context: "workspace" },
  { id: "byspace.workspace.tab.previous", title: "Previous tab", context: "workspace" },
  { id: "byspace.workspace.tab.next", title: "Next tab", context: "workspace" },
  { id: "byspace.workspace.tab.open.changes", title: "Open changes", context: "workspace" },
  { id: "byspace.workspace.tab.open.files", title: "Open files", context: "workspace" },
  {
    id: "byspace.workspace.tab.open.pull-request",
    title: "Open pull request",
    context: "workspace",
  },
  {
    id: "byspace.workspace.tab.open.pull-request.side-pane",
    title: "Open pull request in side pane",
    context: "workspace",
  },
  {
    id: "byspace.workspace.tab.open.pull-request.focused-pane",
    title: "Open pull request in focused pane",
    context: "workspace",
  },
  { id: "byspace.workspace.tab.rename-current", title: "Rename tab", context: "workspace" },
  { id: "byspace.workspace.tab.reload-current", title: "Reload agent", context: "workspace" },
  {
    id: "byspace.workspace.tab.copy-resume-command",
    title: "Copy resume command",
    context: "workspace",
  },
  { id: "byspace.workspace.tab.copy-id", title: "Copy id", context: "workspace" },
  { id: "byspace.workspace.tab.copy-file-path", title: "Copy file path", context: "workspace" },
  { id: "byspace.workspace.tab.reveal-in-files", title: "Reveal in files", context: "workspace" },
  { id: "byspace.workspace.tab.close-left", title: "Close tabs to the left", context: "workspace" },
  {
    id: "byspace.workspace.tab.close-right",
    title: "Close tabs to the right",
    context: "workspace",
  },
  { id: "byspace.workspace.tab.close-others", title: "Close other tabs", context: "workspace" },

  // Panes
  { id: "byspace.workspace.pane.split.right", title: "Split pane right", context: "workspace" },
  { id: "byspace.workspace.pane.split.down", title: "Split pane down", context: "workspace" },
  { id: "byspace.workspace.pane.focus.left", title: "Focus pane left", context: "workspace" },
  { id: "byspace.workspace.pane.focus.right", title: "Focus pane right", context: "workspace" },
  { id: "byspace.workspace.pane.focus.up", title: "Focus pane up", context: "workspace" },
  { id: "byspace.workspace.pane.focus.down", title: "Focus pane down", context: "workspace" },
  { id: "byspace.workspace.pane.move-tab.left", title: "Move tab left", context: "workspace" },
  { id: "byspace.workspace.pane.move-tab.right", title: "Move tab right", context: "workspace" },
  { id: "byspace.workspace.pane.move-tab.up", title: "Move tab up", context: "workspace" },
  { id: "byspace.workspace.pane.move-tab.down", title: "Move tab down", context: "workspace" },
  {
    id: "byspace.workspace.pane.maximize.toggle",
    title: "Toggle maximize pane",
    context: "workspace",
  },
  { id: "byspace.workspace.pane.close", title: "Close pane", context: "workspace" },

  // Composer
  { id: "byspace.agent.interrupt", title: "Interrupt agent", context: "agent" },
  { id: "byspace.message-input.focus", title: "Focus message input", context: "agent" },
  { id: "byspace.message-input.model-toggle", title: "Toggle model picker", context: "agent" },
  { id: "byspace.message-input.effort-cycle", title: "Cycle effort", context: "agent" },
  { id: "byspace.message-input.mode-cycle", title: "Cycle agent mode", context: "agent" },
  { id: "byspace.message-input.voice-toggle", title: "Toggle voice mode", context: "agent" },
  { id: "byspace.message-input.voice-mute-toggle", title: "Mute voice mode", context: "agent" },
  { id: "byspace.message-input.dictation-toggle", title: "Start/stop dictation", context: "agent" },
  { id: "byspace.message-input.dictation-confirm", title: "Confirm dictation", context: "agent" },
];
