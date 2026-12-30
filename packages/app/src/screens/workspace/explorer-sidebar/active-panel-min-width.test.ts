import { describe, expect, it } from "vitest";
import { sourceFilePanel } from "@/file-panels/catalog";
import type { PluginFilePanel } from "@/file-panels/panels";
import { createInstalledPlugin } from "@/test/installed-plugin";
import type { InstalledPlugin } from "@/plugins/types";
import { resolveActiveExplorerPanelMinWidth } from "./active-panel-min-width";

function createTestPlugin(): InstalledPlugin {
  const plugin = createInstalledPlugin("srv");
  const Component = () => null;
  return {
    ...plugin,
    workspacePanels: [
      {
        id: "wide-workspace",
        context: "workspace",
        title: "Wide Workspace",
        icon: "PanelsTopLeft",
        locations: ["explorer"],
        minWidth: 480,
        Component,
      },
      {
        id: "wide-agent",
        context: "agent",
        title: "Wide Agent",
        icon: "Scan",
        locations: ["explorer"],
        minWidth: 520,
        Component,
      },
    ],
    filePanels: [
      {
        id: "wide-pdf",
        title: "Wide PDF",
        icon: "FileText",
        files: { extensions: ["pdf"] },
        minWidth: 600,
        Component,
      },
    ],
  };
}

describe("resolveActiveExplorerPanelMinWidth", () => {
  it("resolves minWidth across plugin workspace, agent, and file panels", () => {
    const plugin = createTestPlugin();
    const pdfContribution = plugin.filePanels[0]!;
    const pdfPanel: PluginFilePanel = {
      id: `plugin:${plugin.id}/${pdfContribution.id}`,
      builtin: false,
      files: pdfContribution.files,
      plugin,
      contribution: pdfContribution,
    };

    expect(
      resolveActiveExplorerPanelMinWidth({
        target: { kind: "files" },
        plugin: null,
        filePanel: null,
      }),
    ).toBeUndefined();

    expect(
      resolveActiveExplorerPanelMinWidth({
        target: {
          kind: "plugin",
          pluginId: plugin.id,
          panelId: "wide-workspace",
          context: "workspace",
        },
        plugin,
        filePanel: null,
      }),
    ).toBe(480);

    expect(
      resolveActiveExplorerPanelMinWidth({
        target: {
          kind: "plugin",
          pluginId: plugin.id,
          panelId: "wide-agent",
          context: "agent",
          agentId: "agent-1",
        },
        plugin,
        filePanel: null,
      }),
    ).toBe(520);

    expect(
      resolveActiveExplorerPanelMinWidth({
        target: { kind: "file", path: "docs/spec.pdf" },
        plugin: null,
        filePanel: pdfPanel,
      }),
    ).toBe(600);

    expect(
      resolveActiveExplorerPanelMinWidth({
        target: { kind: "file", path: "docs/spec.pdf" },
        plugin: null,
        filePanel: sourceFilePanel,
      }),
    ).toBeUndefined();
  });
});
