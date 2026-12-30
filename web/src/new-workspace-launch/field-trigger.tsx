import { forwardRef, type ReactNode } from "react";
import { useIsCompactFormFactor } from "@/constants/layout";
import { ComboboxTrigger, type ComboboxTriggerProps } from "@/widgets/combobox-trigger";

export const COMPACT_WORKSPACE_FIELD =
  "h-14 w-full justify-between rounded-xl bg-muted/50 px-3 text-left font-normal";

export function CompactWorkspaceValue({ label, children }: { label: string; children: ReactNode }) {
  return (
    <span className="flex min-w-0 flex-1 flex-col gap-0.5">
      <span className="truncate text-xs text-muted-foreground">{label}</span>
      <span className="flex min-w-0 items-center gap-1.5 text-sm text-foreground">{children}</span>
    </span>
  );
}

interface NewWorkspaceFieldTriggerProps extends ComboboxTriggerProps {
  fieldLabel: string;
}

export const NewWorkspaceFieldTrigger = forwardRef<
  HTMLButtonElement,
  NewWorkspaceFieldTriggerProps
>(function NewWorkspaceFieldTrigger({ fieldLabel, children, ...props }, ref) {
  const isCompact = useIsCompactFormFactor();
  return (
    <ComboboxTrigger
      ref={ref}
      {...props}
      className={isCompact ? COMPACT_WORKSPACE_FIELD : props.className}
    >
      {isCompact ? (
        <CompactWorkspaceValue label={fieldLabel}>{children}</CompactWorkspaceValue>
      ) : (
        children
      )}
    </ComboboxTrigger>
  );
});
