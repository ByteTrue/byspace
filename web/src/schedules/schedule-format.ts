import { i18n } from "@/i18n/i18next";
import type { ScheduleCadence, ScheduleSummary } from "@/protocol/schedule/types";
import { validateCronExpression } from "@/protocol/schedule/cron-expression";

export type IntervalUnit = "minutes" | "hours" | "days";
type CronCadence = Extract<ScheduleCadence, { type: "cron" }>;

const MS_PER_MINUTE = 60_000;
const MS_PER_HOUR = MS_PER_MINUTE * 60;
const MS_PER_DAY = MS_PER_HOUR * 24;

const UNIT_MS: Record<IntervalUnit, number> = {
  minutes: MS_PER_MINUTE,
  hours: MS_PER_HOUR,
  days: MS_PER_DAY,
};

export function isNewAgentSchedule(schedule: ScheduleSummary): boolean {
  return schedule.target.type === "new-agent";
}

export function scheduleProductName(schedule: ScheduleSummary): "Heartbeat" | "Schedule" {
  return schedule.target.type === "agent" ? "Heartbeat" : "Schedule";
}

export function resolveScheduleTitle(schedule: ScheduleSummary): string {
  const name = schedule.name?.trim();
  if (name) {
    return name;
  }
  if (schedule.target.type === "new-agent") {
    const configTitle = schedule.target.config.title?.trim();
    if (configTitle) {
      return configTitle;
    }
  }
  const firstPromptLine = schedule.prompt
    .split("\n")
    .map((line) => line.trim())
    .find((line) => line.length > 0);
  return firstPromptLine || `Untitled ${scheduleProductName(schedule).toLowerCase()}`;
}

function pluralize(value: number, noun: string): string {
  return value === 1 ? `1 ${noun}` : `${value} ${noun}s`;
}

export function everyMsToParts(ms: number): { value: number; unit: IntervalUnit } {
  if (!Number.isFinite(ms) || ms <= 0) {
    return { value: 1, unit: "hours" };
  }
  if (ms % MS_PER_DAY === 0) {
    return { value: ms / MS_PER_DAY, unit: "days" };
  }
  if (ms % MS_PER_HOUR === 0) {
    return { value: ms / MS_PER_HOUR, unit: "hours" };
  }
  return { value: Math.max(1, Math.round(ms / MS_PER_MINUTE)), unit: "minutes" };
}

export function partsToEveryMs(value: number, unit: IntervalUnit): number {
  const normalized = Number.isFinite(value) ? Math.max(1, Math.round(value)) : 1;
  return normalized * UNIT_MS[unit];
}

const UNIT_NOUN: Record<IntervalUnit, string> = {
  minutes: "minute",
  hours: "hour",
  days: "day",
};

function formatEvery(everyMs: number): string {
  const { value, unit } = everyMsToParts(everyMs);
  return `Every ${pluralize(value, UNIT_NOUN[unit])}`;
}

export function formatHeartbeatInterval(everyMs: number): string {
  const { value, unit } = everyMsToParts(everyMs);
  const wholeMinutes = everyMs % MS_PER_MINUTE === 0;
  const interval = new Intl.NumberFormat(i18n.language, {
    style: "unit",
    unit: wholeMinutes ? UNIT_NOUN[unit] : "second",
    unitDisplay: "long",
  }).format(wholeMinutes ? value : everyMs / 1000);
  return i18n.t("agentHeartbeats.interval", { interval });
}

export function formatCadence(cadence: ScheduleCadence): string {
  if (cadence.type === "every") {
    return formatEvery(cadence.everyMs);
  }
  return describeCron(cadence) ?? cadence.expression;
}

/**
 * Humanize a handful of common 5-field cron shapes. Returns null when the
 * expression is valid but not one of the recognized patterns (callers fall
 * back to showing the raw expression).
 */
export function describeCron(cadence: CronCadence): string | null {
  const trimmed = cadence.expression.trim();
  if (validateCron(trimmed) !== null) {
    return null;
  }

  const [minute, hour, dayOfMonth, month, dayOfWeek] = trimmed.split(/\s+/);

  // Only humanize the simple "fixed time" family: literal minute/hour with the
  // date fields either wildcarded or a recognized day-of-week constraint.
  const minuteNum = Number.parseInt(minute, 10);
  const isLiteralMinute = /^\d+$/.test(minute);
  const isWildcardMonth = month === "*";
  const isWildcardDom = dayOfMonth === "*";

  if (minute === "*" && hour === "*" && isWildcardMonth && isWildcardDom && dayOfWeek === "*") {
    return i18n.t("agentHeartbeats.minute");
  }

  if (!isLiteralMinute || !isWildcardMonth || !isWildcardDom) {
    return null;
  }

  // "Every hour" / "Every hour at :MM"
  if (hour === "*") {
    if (dayOfWeek !== "*") {
      return null;
    }
    return minuteNum === 0
      ? i18n.t("agentHeartbeats.hour")
      : i18n.t("agentHeartbeats.hourAt", { minute: pad2(minuteNum) });
  }

  if (!/^\d+$/.test(hour)) {
    return null;
  }
  const time = `${pad2(Number.parseInt(hour, 10))}:${pad2(minuteNum)}`;
  const timezone = cadence.timezone ?? "UTC";
  const dayLabel = describeCronDay(dayOfWeek);
  return dayLabel ? i18n.t("agentHeartbeats.dayAt", { day: dayLabel, time, timezone }) : null;
}

function describeCronDay(dayOfWeek: string): string | null {
  if (dayOfWeek === "*") {
    return i18n.t("agentHeartbeats.daily");
  }
  if (dayOfWeek === "1-5") {
    return i18n.t("agentHeartbeats.weekdays");
  }
  if (dayOfWeek === "0,6" || dayOfWeek === "6,0") {
    return i18n.t("agentHeartbeats.weekends");
  }
  if (/^[0-6]$/.test(dayOfWeek)) {
    // 2023-01-01 is Sunday, cron weekday zero.
    const day = new Date(Date.UTC(2023, 0, 1 + Number(dayOfWeek))).toLocaleDateString(
      i18n.language,
      { weekday: "long", timeZone: "UTC" },
    );
    return i18n.t("agentHeartbeats.weekly", { day });
  }
  return null;
}

export function validateCron(expr: string): string | null {
  const trimmed = expr.trim();
  if (!trimmed) {
    return "Enter a cron expression";
  }

  const error = validateCronExpression(trimmed);
  return error?.replace(/^Invalid cron /, "Invalid ") ?? null;
}

export function formatHeartbeatNextRun(iso: string, timeZone: string | undefined): string {
  const date = new Date(iso);
  const options: Intl.DateTimeFormatOptions = { dateStyle: "medium", timeStyle: "short" };
  try {
    return date.toLocaleString(i18n.language, { ...options, timeZone });
  } catch (error) {
    // The host's timezone database can include zones the browser doesn't recognize.
    if (!(error instanceof RangeError)) throw error;
    return date.toLocaleString(i18n.language, { ...options, timeZone: "UTC" }) + " UTC";
  }
}

function pad2(value: number): string {
  return value < 10 ? `0${value}` : String(value);
}

/**
 * Forward-relative description of the next run, e.g. "in 3h", "in 2d", "soon".
 * Returns "" when there is no scheduled next run.
 */
export function formatNextRun(iso: string | null): string {
  if (!iso) {
    return "";
  }
  const target = new Date(iso).getTime();
  if (Number.isNaN(target)) {
    return "";
  }

  const diffMs = target - Date.now();
  if (diffMs <= 0) {
    return "soon";
  }
  if (diffMs < MS_PER_MINUTE) {
    return "soon";
  }
  if (diffMs < MS_PER_HOUR) {
    return `in ${Math.round(diffMs / MS_PER_MINUTE)}m`;
  }
  if (diffMs < MS_PER_DAY) {
    return `in ${Math.round(diffMs / MS_PER_HOUR)}h`;
  }
  return `in ${Math.round(diffMs / MS_PER_DAY)}d`;
}
