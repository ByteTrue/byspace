import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import type { ScheduleSummary } from "@/protocol/schedule/types";
import { formatHeartbeatNextRun, formatNextRun } from "./schedule-format";

export function ScheduleTiming({
  schedule,
  offline,
  relative = false,
}: {
  schedule?: ScheduleSummary;
  offline: boolean;
  relative?: boolean;
}) {
  const { t } = useTranslation();
  const next = schedule?.nextRunAt;
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    if (!offline || !next || Date.parse(next) <= now) return;
    const remaining = Date.parse(next) - Date.now();
    if (!Number.isFinite(remaining)) return;
    const timer = setTimeout(() => setNow(Date.now()), Math.max(0, Math.min(remaining, 60000)));
    return () => clearTimeout(timer);
  }, [offline, next, now]);
  const zone = schedule?.cadence.type === "cron" ? schedule.cadence.timezone : undefined;
  const available =
    schedule?.status === "active" &&
    next &&
    Number.isFinite(Date.parse(next)) &&
    (!offline ||
      (Date.parse(next) > now && (!schedule.expiresAt || Date.parse(schedule.expiresAt) > now)));
  return (
    <span className="text-sm text-muted-foreground">
      {available ? (
        <>
          {offline ? t("scheduleEditor.offlineEstimate") : t("agentHeartbeats.nextRun")}{" "}
          <time dateTime={next}>
            {relative ? formatNextRun(next) : formatHeartbeatNextRun(next, zone)}
          </time>
        </>
      ) : (
        t(offline ? "scheduleEditor.offlineUnavailable" : "scheduleEditor.timingUnavailable")
      )}
    </span>
  );
}
