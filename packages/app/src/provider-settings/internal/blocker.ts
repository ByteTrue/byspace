import type { TFunction } from "i18next";
import type { ProviderInstallationState } from "@/components/provider-installation-section";
import type { SettingsRowHintStatus } from "@/components/settings";
import type { ProviderEntry } from "./provider-config";

// Older hosts reported unavailable with no further detail for missing CLIs.
// Newer hosts can also reject configuration before attempting a lookup.
export function reportsMissingCli(entry: Pick<ProviderEntry, "status" | "error">): boolean {
  return (
    entry.status === "unavailable" &&
    (!entry.error?.trim() || /\bCLI not found\b/i.test(entry.error))
  );
}

/** What keeps a provider from running. */
export type Blocker =
  | { kind: "notInstalled" }
  | { kind: "disabled" }
  /** Cannot run until this required secret is set. */
  | { kind: "secretRequired"; field: string }
  /** The provider failed. A null message has no detail to show. */
  | { kind: "failing"; message: string | null };

/**
 * What keeps the provider from running, or null. The list row and the page's status line both read
 * it, so the two never disagree.
 */
export function readBlocker(
  entry: ProviderEntry,
  state: ProviderInstallationState,
  missingSecret: string | null,
): Blocker | null {
  // A missing CLI wins over Disabled, so the row offers no switch that turning on would take away.
  // Without an inspection a disabled provider is only Disabled: the host never probes it.
  const inspection = state.status === "ready" ? state.installation?.inspection : undefined;
  if (inspection?.status === "not_installed") return { kind: "notInstalled" };
  if (!entry.enabled) return { kind: "disabled" };
  if (reportsMissingCli(entry)) return { kind: "notInstalled" };
  if (entry.status === "error" || entry.status === "unavailable") {
    if (missingSecret !== null) return { kind: "secretRequired", field: missingSecret };
    const message = entry.error?.trim() || null;
    if (entry.provider === "codex" && message === "Disabled or unsupported Codex configuration") {
      // Disabled entries returned above. The enabled configuration was rejected.
      return { kind: "failing", message: "Unsupported Codex configuration" };
    }
    return { kind: "failing", message };
  }
  return null;
}

/**
 * Whether the provider can be turned on or off, on its row and in its menu alike. One that is not
 * installed has nothing to turn on: the picker leaves it out already.
 */
export function canSetEnabled(entry: ProviderEntry, state: ProviderInstallationState): boolean {
  if (entry.enabled && entry.status === "unavailable") return false;
  return readBlocker(entry, state, null)?.kind !== "notInstalled";
}

/**
 * The words and mark for a blocker that is not a failure, the same on the list row and the page.
 * None takes the error tone: a required secret nobody has set yet is a field to fill in. A failure
 * is worded by each surface, because the row shows the host's message and the page opens it.
 */
export function describeBlocker(
  blocker: Exclude<Blocker, { kind: "failing" }>,
  t: TFunction,
): { text: string; mark: SettingsRowHintStatus | undefined } {
  switch (blocker.kind) {
    case "notInstalled":
      return { text: t("settings.providers.statuses.notInstalled"), mark: undefined };
    case "disabled":
      return { text: t("settings.providers.statuses.disabled"), mark: undefined };
    case "secretRequired":
      return {
        text: t("settings.providers.instance.needsField", { field: blocker.field }),
        mark: undefined,
      };
  }
}
