import { useMemo } from "react";
import type { ShortcutSectionInput } from "@/core-actions";
import type { InstalledPlugin } from "../types";
import { pluginRegistryId } from "./ids";

/**
 * One Settings → Shortcuts section per plugin, titled with its name, with a row
 * per action. A plugin installed on several hosts is one section, and each of
 * its actions one row.
 */
export function buildPluginShortcutSections(
  plugins: readonly Pick<InstalledPlugin, "id" | "actions" | "i18n" | "locale">[],
  names: ReadonlyMap<string, string>,
): ShortcutSectionInput[] {
  const sections = new Map<string, { title: string; rows: Map<string, string> }>();
  for (const plugin of plugins) {
    const section = sections.get(plugin.id) ?? {
      title: names.get(plugin.id) ?? plugin.id,
      rows: new Map<string, string>(),
    };
    sections.set(plugin.id, section);
    for (const action of plugin.actions) {
      const actionId = pluginRegistryId(plugin.id, action.id);
      if (!section.rows.has(actionId)) {
        section.rows.set(actionId, plugin.i18n.resolve(action.title, plugin.locale));
      }
    }
  }
  return [...sections].map(([pluginId, section]) => ({
    id: `plugin:${pluginId}`,
    title: section.title,
    rows: [...section.rows].map(([actionId, label]) => ({ actionId, label })),
  }));
}

/** The sections of `plugins`, the installed plugins, for Settings → Shortcuts and the shortcuts dialog. */
export function usePluginShortcutSections(
  plugins: readonly Pick<InstalledPlugin, "id" | "actions" | "i18n" | "locale">[],
): ShortcutSectionInput[] {
  return useMemo(() => buildPluginShortcutSections(plugins, new Map()), [plugins]);
}
