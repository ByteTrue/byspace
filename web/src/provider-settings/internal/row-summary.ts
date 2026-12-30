import type { Translate } from "@/i18n/translate";
import { filterSelectableModels } from "@/provider-selection/model-catalog";
import type { ProviderEntry } from "./provider-config";

export type ProviderRowSummaryTone = "muted" | "warning" | "danger";

export interface ProviderRowSummary {
  text: string;
  tone: ProviderRowSummaryTone;
}

/**
 * The one line under a provider's name in a list: why it needs attention, or its version and how
 * many models it offers.
 */
export function readRowSummary(input: { entry: ProviderEntry; t: Translate }): ProviderRowSummary {
  const { entry, t } = input;
  if (!entry.enabled) {
    return { text: t("settings.providers.statuses.disabled"), tone: "muted" };
  }
  if (entry.modelsStale) {
    return { text: t("settings.providers.list.stale"), tone: "warning" };
  }
  if (entry.status === "error" && entry.models?.length) {
    return { text: t("settings.providers.list.partial"), tone: "warning" };
  }
  if (entry.status === "unavailable") {
    return { text: t("settings.providers.statuses.notInstalled"), tone: "muted" };
  }
  if (entry.status === "error") {
    return {
      text: entry.error?.trim() || t("settings.providers.statuses.error"),
      tone: "danger",
    };
  }
  if (entry.status === "loading" && !entry.models?.length) {
    return { text: t("settings.providers.statuses.loading"), tone: "muted" };
  }
  const modelCount = filterSelectableModels(entry.models ?? null)?.length ?? 0;
  let modelsText: string | null = null;
  if (modelCount === 1) {
    modelsText = t("settings.providers.models.one");
  } else if (modelCount > 1) {
    modelsText = t("settings.providers.models.many", { count: modelCount });
  }
  return {
    text: modelsText ?? t("settings.providers.statuses.available"),
    tone: "muted",
  };
}
