import { useEffect, useMemo, useRef } from "react";
import { useTranslation } from "react-i18next";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { useProviderDetail } from "./internal/provider-detail";
import { ProviderGlyph } from "./internal/provider-glyph";
import { OVERLAY_SHEET_FRAME, type ProviderSheetFrame } from "./internal/sheet-frame";

export interface ProviderDetailSheetTarget {
  serverId: string;
  provider: string;
}

const EMPTY_SHEET_HEADER: SheetHeader = { title: "" };

/**
 * The provider detail view in a sheet, opened from the model picker or onboarding so the user
 * stays in the draft they were configuring.
 */
export function ProviderDetailSheet({
  target,
  onClose,
  frame = OVERLAY_SHEET_FRAME,
}: {
  target: ProviderDetailSheetTarget | null;
  onClose: () => void;
  frame?: ProviderSheetFrame;
}) {
  // Hold the last target across the close animation so the sheet doesn't blank while dismissing.
  const lastTargetRef = useRef<ProviderDetailSheetTarget | null>(target);
  useEffect(() => {
    if (target) lastTargetRef.current = target;
  }, [target]);
  const active = target ?? lastTargetRef.current;

  return (
    <AdaptiveModalSheet
      header={EMPTY_SHEET_HEADER}
      visible={Boolean(target)}
      onClose={onClose}
      desktopMaxWidth={frame.desktopMaxWidth ?? 520}
      desktopHeight={frame.desktopHeight}
      snapPoints={frame.snapPoints}
      showCloseButton={!frame.returns}
      testID="provider-detail-sheet"
    >
      {active ? (
        <SheetBody
          serverId={active.serverId}
          providerId={active.provider}
          returns={Boolean(frame.returns)}
          onClose={onClose}
        />
      ) : null}
    </AdaptiveModalSheet>
  );
}

function SheetBody({
  serverId,
  providerId,
  returns,
  onClose,
}: {
  serverId: string;
  providerId: string;
  returns: boolean;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const { label, subtitle, body } = useProviderDetail({
    serverId,
    providerId,
    onRemoved: onClose,
  });

  const header = useMemo<SheetHeader>(
    () => ({
      title: label,
      subtitle,
      leading: <ProviderGlyph serverId={serverId} provider={providerId} />,
      ...(returns ? { back: { onPress: onClose, label: t("common.actions.back") } } : {}),
    }),
    [label, onClose, providerId, returns, serverId, subtitle, t],
  );

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-row items-center gap-2.5">
        {header.leading}
        <div className="flex min-w-0 flex-1 flex-col">
          <span className="truncate text-sm font-medium text-foreground">{header.title}</span>
          {header.subtitle ? (
            <span className="truncate text-xs text-muted-foreground">{header.subtitle}</span>
          ) : null}
        </div>
      </div>
      {body}
    </div>
  );
}
