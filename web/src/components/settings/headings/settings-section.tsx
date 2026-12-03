import { ChevronRight } from "lucide-react";
import { useState, type CSSProperties, type ReactNode } from "react";
import { SettingsInfoTip } from "@/components/settings/headings/settings-info-tip";
import { ICON_SIZE } from "@/styles/theme";
import { cn } from "cn";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/ui/collapsible";

export interface SettingsSectionProps {
  title?: string;
  description?: ReactNode;
  /** What this section is for, as an info tooltip on the header. */
  info?: ReactNode;
  trailing?: ReactNode;
  testID?: string;
  style?: CSSProperties;
  /** Drops the bottom margin, for the last section of a SettingsGroup. */
  flush?: boolean;
  /** Makes the section a disclosure: the header toggles it. */
  collapsible?: boolean;
  /** Opens folded. */
  defaultCollapsed?: boolean;
  /** Summary shown on the header while collapsed. */
  collapsedSummary?: ReactNode;
  children: ReactNode;
}

function buildSectionHeader({
  title,
  info,
  testID,
  collapsible,
  isExpanded,
  collapsedSummary,
}: {
  title?: string;
  info?: ReactNode;
  testID?: string;
  collapsible: boolean;
  isExpanded: boolean;
  collapsedSummary?: ReactNode;
}): ReactNode {
  if (!title) {
    return null;
  }
  const infoTestId = testID ? `${testID}-info` : undefined;
  const showSummary = collapsible && !isExpanded && Boolean(collapsedSummary);
  return (
    <span className="flex min-w-0 shrink items-center gap-2">
      <span className="text-xs text-muted-foreground">{title}</span>
      {info ? <SettingsInfoTip title={title} info={info} testID={infoTestId} /> : null}
      {showSummary ? (
        <span className="shrink truncate text-xs text-muted-foreground">{collapsedSummary}</span>
      ) : null}
    </span>
  );
}

export function SettingsSection({
  title,
  description,
  info,
  trailing,
  testID,
  style,
  flush,
  collapsible = false,
  defaultCollapsed = false,
  collapsedSummary,
  children,
}: SettingsSectionProps) {
  const [isExpanded, setIsExpanded] = useState(!defaultCollapsed);
  const header = buildSectionHeader({
    title,
    info,
    testID,
    collapsible,
    isExpanded,
    collapsedSummary,
  });
  const hasTopRow = Boolean(header || trailing);
  const hasHeadingBlock = Boolean(hasTopRow || description);
  const toggleTestId = testID ? `${testID}-toggle` : undefined;

  return (
    <Collapsible
      open={!collapsible || isExpanded}
      onOpenChange={setIsExpanded}
      className={cn("flex flex-col", !flush && "mb-6")}
      style={style}
      data-testid={testID}
    >
      {hasHeadingBlock ? (
        <div className="mb-3 ml-1 flex flex-col gap-1">
          {hasTopRow ? (
            <div className="flex items-center justify-between gap-2">
              {collapsible && header ? (
                <CollapsibleTrigger
                  aria-label={title}
                  className="flex flex-1 items-center gap-2 text-left"
                  data-testid={toggleTestId}
                >
                  {header}
                  <ChevronRight
                    size={ICON_SIZE.sm}
                    className={cn("shrink-0 text-muted-foreground", isExpanded && "rotate-90")}
                  />
                </CollapsibleTrigger>
              ) : (
                header
              )}
              {trailing}
            </div>
          ) : null}
          {description ? (
            <span className="text-xs text-muted-foreground">{description}</span>
          ) : null}
        </div>
      ) : null}
      <CollapsibleContent className="flex flex-col gap-3">{children}</CollapsibleContent>
    </Collapsible>
  );
}
