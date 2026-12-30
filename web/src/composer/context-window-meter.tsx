// Port of archive/expo-app:packages/app/src/components/context-window-meter.tsx: a ring for how full the context
// window is (grey, amber past 70%, red past 90%), a track-only ring while usage is pending, and a
// tooltip with tokens and session cost.
import { UsageDetails } from "@/provider-settings/usage-details";
import { AgentReports } from "@/provider-settings/usage-cards";
import { useTranslation } from "react-i18next";
import { formatTokenCount } from "@/composer/context-window-meter.utils";
import { cn } from "cn";

const SVG_SIZE = 14;
const COMPACT_SVG_SIZE = 12;
const COMPACT_RADIUS = 5;
const COMPACT_STROKE_WIDTH = 1.75;

function getUsagePercentage(maxTokens: number, usedTokens: number): number | null {
  if (
    !Number.isFinite(maxTokens) ||
    maxTokens <= 0 ||
    !Number.isFinite(usedTokens) ||
    usedTokens < 0
  )
    return null;
  return (usedTokens / maxTokens) * 100;
}

function formatSessionCost(value: number): string | null {
  if (!Number.isFinite(value) || value <= 0) return null;
  return value < 0.01 ? `$${value.toFixed(4)}` : `$${value.toFixed(2)}`;
}

function meterProgressClass(percentage: number): string {
  if (percentage > 90) return "text-destructive";
  if (percentage >= 70) return "text-amber-500";
  return "text-muted-foreground";
}

function getMeterGeometry(showPercentage: boolean, glyphSize?: number) {
  if (showPercentage) {
    return {
      svgSize: COMPACT_SVG_SIZE,
      radius: COMPACT_RADIUS,
      strokeWidth: COMPACT_STROKE_WIDTH,
      circumference: 2 * Math.PI * COMPACT_RADIUS,
    };
  }
  const svgSize = glyphSize ?? SVG_SIZE;
  return {
    svgSize,
    radius: (svgSize - 2) / 2,
    strokeWidth: 2,
    circumference: Math.PI * (svgSize - 2),
  };
}

const CONTAINER = "flex h-7 items-center justify-center rounded-full";

export function ContextWindowMeter({
  serverId,
  agentId,
  maxTokens,
  usedTokens,
  totalCostUsd,
  showPercentage = false,
  pending = false,
  glyphSize,
}: {
  serverId: string;
  agentId: string;
  maxTokens: number | null;
  usedTokens: number | null;
  totalCostUsd?: number | null;
  showPercentage?: boolean;
  /** Reserve the meter footprint and show a loading ring while usage is pending. */
  pending?: boolean;
  /** Optional glyph envelope for icon-toolbar alignment. */
  glyphSize?: number;
}) {
  const { t } = useTranslation();

  const percentage =
    maxTokens !== null && usedTokens !== null ? getUsagePercentage(maxTokens, usedTokens) : null;
  const { svgSize, radius, strokeWidth, circumference } = getMeterGeometry(
    showPercentage,
    glyphSize,
  );
  const center = svgSize / 2;
  const containerClass = cn(CONTAINER, showPercentage ? "gap-1" : "w-7");
  const track = (
    <circle
      cx={center}
      cy={center}
      r={radius}
      fill="none"
      stroke="var(--accent)"
      strokeWidth={strokeWidth}
    />
  );

  // Missing context must not hide this Agent's separately reported quota.
  const clampedPercentage = Math.max(0, Math.min(100, percentage ?? 0));
  const roundedPercentage = percentage === null ? null : Math.round(percentage);
  const dashOffset = circumference - (clampedPercentage / 100) * circumference;
  const formattedSessionCost =
    typeof totalCostUsd === "number" ? formatSessionCost(totalCostUsd) : null;
  const trigger = (
    <button
      type="button"
      className={containerClass}
      data-testid="context-window-meter"
      aria-label={
        roundedPercentage === null
          ? t("contextWindow.title")
          : t("contextWindow.accessibility", {
              percentage: roundedPercentage,
            })
      }
    >
      <svg
        width={svgSize}
        height={svgSize}
        viewBox={`0 0 ${svgSize} ${svgSize}`}
        className="-rotate-90"
        aria-hidden="true"
      >
        {track}
        <circle
          cx={center}
          cy={center}
          r={radius}
          fill="none"
          stroke="currentColor"
          className={meterProgressClass(clampedPercentage)}
          strokeWidth={strokeWidth}
          strokeLinecap="round"
          strokeDasharray={circumference}
          strokeDashoffset={dashOffset}
        />
      </svg>
      {showPercentage && roundedPercentage !== null ? (
        <span className="text-sm text-muted-foreground">{`${roundedPercentage}%`}</span>
      ) : null}
    </button>
  );
  return (
    <UsageDetails title={t("contextWindow.title")}>
      {trigger}
      <div className="flex min-w-[200px] flex-col gap-1.5">
        {roundedPercentage === null || usedTokens === null || maxTokens === null ? (
          <span>{t(pending ? "usage.pending" : "usage.unknown")}</span>
        ) : (
          <>
            <span>{t("contextWindow.used", { percentage: roundedPercentage })}</span>
            <span className="text-xs text-muted-foreground">
              {t("contextWindow.tokens", {
                used: formatTokenCount(usedTokens),
                max: formatTokenCount(maxTokens),
              })}
            </span>
          </>
        )}
        {formattedSessionCost ? (
          <span className="text-xs text-muted-foreground">
            {t("contextWindow.sessionCost", { cost: formattedSessionCost })}
          </span>
        ) : null}
      </div>
      <AgentReports
        key={JSON.stringify([serverId, agentId])}
        serverId={serverId}
        agentId={agentId}
      />
    </UsageDetails>
  );
}
