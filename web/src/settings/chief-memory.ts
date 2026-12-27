import type { ChiefConfig, ChiefConfigPatch, ChiefRuntimeStatus } from "@/protocol/messages";
import type { Translate } from "@/i18n/translate";

export const TIMEZONE_MODE_AUTO = "auto";
export const TIMEZONE_MODE_MANUAL = "manual";

/** Mirrors chief.DefaultSessionTTLMinutes: an unset window archives after this many idle minutes. */
export const DEFAULT_IDLE_WINDOW_MINUTES = 15;

export interface ChiefMemoryDraft {
  idleWindowMinutes: string;
  timezone: string;
  timezoneMode: string;
  dreamCron: string;
  dreamModelOverride: string;
}

export interface ChiefMemoryValidationResult {
  idleWindowError: string | null;
  timezoneError: string | null;
  hasErrors: boolean;
}

/**
 * The daemon infers manual for a zone pinned without a mode, and reports the mode it actually runs
 * in. A stored mode it does not honour would leave both tabs unselected, so the card shows the
 * mode Chief schedules in and keeps it selectable.
 */
function resolveTimezoneMode(
  persistedMode: string,
  timezone: string,
  effectiveMode: ChiefRuntimeStatus["timezoneMode"] | undefined,
): string {
  if (persistedMode === TIMEZONE_MODE_AUTO || persistedMode === TIMEZONE_MODE_MANUAL) {
    return persistedMode;
  }
  if (persistedMode === "" && timezone !== "") {
    return TIMEZONE_MODE_MANUAL;
  }
  return effectiveMode === TIMEZONE_MODE_MANUAL ? TIMEZONE_MODE_MANUAL : TIMEZONE_MODE_AUTO;
}

/**
 * The draft mirrors how the daemon reads the config: the idle window it stored, or the default; and
 * a zone pinned without a mode counts as manual.
 */
export function buildChiefMemoryDraft(
  chief: ChiefConfig | undefined,
  effectiveTimezoneMode?: ChiefRuntimeStatus["timezoneMode"],
): ChiefMemoryDraft {
  const timezone = chief?.timezone?.trim() ?? "";
  const persistedMode = chief?.timezoneMode?.trim() ?? "";
  const idleWindowMinutes = chief?.sessionTtlMinutes ?? DEFAULT_IDLE_WINDOW_MINUTES;
  return {
    idleWindowMinutes: String(idleWindowMinutes),
    timezone,
    timezoneMode: resolveTimezoneMode(persistedMode, timezone, effectiveTimezoneMode),
    dreamCron: chief?.dream?.cron ?? "",
    dreamModelOverride: chief?.dream?.modelOverride ?? "",
  };
}

/** Text that is no number at all cannot be sent; everything numeric is left to the daemon. */
export function parseIdleWindowMinutes(raw: string): number | null {
  const text = raw.trim();
  if (text === "") {
    return null;
  }
  const value = Number(text);
  return Number.isFinite(value) ? value : null;
}

function idleWindowErrorFor(draft: ChiefMemoryDraft, t: Translate): string | null {
  if (parseIdleWindowMinutes(draft.idleWindowMinutes) !== null) {
    return null;
  }
  return draft.idleWindowMinutes.trim() === ""
    ? t("settings.host.chiefMemory.errors.requiredIdleWindow")
    : t("settings.host.chiefMemory.errors.invalidIdleWindow");
}

export function validateChiefMemoryDraft(
  draft: ChiefMemoryDraft,
  t: Translate,
): ChiefMemoryValidationResult {
  const idleWindowError = idleWindowErrorFor(draft, t);
  // An empty pin in manual mode would silently fall back to the host zone, so it never reaches
  // the daemon.
  const timezoneError =
    draft.timezoneMode === TIMEZONE_MODE_MANUAL && draft.timezone.trim() === ""
      ? t("settings.host.chiefMemory.errors.requiredTimezone")
      : null;
  return { idleWindowError, timezoneError, hasErrors: Boolean(idleWindowError || timezoneError) };
}

/**
 * Writes sessionTtlMinutes, the only idle window key the daemon reads. In auto mode the pin is
 * dropped rather than left behind as a value the daemon would ignore.
 */
export function buildChiefMemoryPatch(draft: ChiefMemoryDraft): ChiefConfigPatch | null {
  const idleWindowMinutes = parseIdleWindowMinutes(draft.idleWindowMinutes);
  if (idleWindowMinutes === null) {
    return null;
  }
  return {
    sessionTtlMinutes: idleWindowMinutes,
    timezone: draft.timezoneMode === TIMEZONE_MODE_AUTO ? "" : draft.timezone.trim(),
    timezoneMode: draft.timezoneMode,
    dream: {
      cron: draft.dreamCron.trim(),
      modelOverride: draft.dreamModelOverride.trim(),
    },
  };
}

function chiefMemoryPatchesEqual(a: ChiefConfigPatch, b: ChiefConfigPatch): boolean {
  return (
    a.sessionTtlMinutes === b.sessionTtlMinutes &&
    a.timezone === b.timezone &&
    a.timezoneMode === b.timezoneMode &&
    a.dream?.cron === b.dream?.cron &&
    a.dream?.modelOverride === b.dream?.modelOverride
  );
}

/**
 * Whether saving the draft would send something other than what the seeded draft already holds.
 * It compares what would be sent rather than the text in the fields: a zone left in the disabled
 * field while auto mode drops the pin, or the whitespace and number formatting the patch
 * normalises away, is not an unsaved change. A window the patch cannot read is one, so it can be
 * discarded with Reset.
 */
export function chiefMemoryDraftHasUnsavedChanges(
  draft: ChiefMemoryDraft,
  seeded: ChiefMemoryDraft,
): boolean {
  const draftPatch = buildChiefMemoryPatch(draft);
  const seededPatch = buildChiefMemoryPatch(seeded);
  if (!draftPatch || !seededPatch) {
    return true;
  }
  return !chiefMemoryPatchesEqual(draftPatch, seededPatch);
}
