import { forwardRef } from "react";
import { useIsCompactFormFactor } from "@/constants/layout";
import { Button } from "@/ui/button";
import { Field, FieldLabel } from "@/ui/field";
import { ComboboxTrigger, type ComboboxTriggerProps } from "@/widgets/combobox-trigger";
import { SELECT_FIELD_BUTTON_CLASS } from "@/widgets/select-field";

interface NewWorkspaceFieldTriggerProps extends ComboboxTriggerProps {
  fieldLabel: string;
}

export const NewWorkspaceFieldTrigger = forwardRef<
  HTMLButtonElement,
  NewWorkspaceFieldTriggerProps
>(function NewWorkspaceFieldTrigger({ fieldLabel, children, ...props }, ref) {
  const isCompact = useIsCompactFormFactor();
  if (!isCompact)
    return (
      <ComboboxTrigger ref={ref} {...props}>
        {children}
      </ComboboxTrigger>
    );
  return (
    <Field>
      <FieldLabel htmlFor={props.testID}>{fieldLabel}</FieldLabel>
      <Button
        ref={ref}
        id={props.testID}
        type="button"
        variant="outline"
        size="lg"
        className={SELECT_FIELD_BUTTON_CLASS}
        data-testid={props.testID}
        aria-label={props.accessibilityLabel}
        disabled={props.disabled}
        onClick={props.onPress}
      >
        {children}
        {props.chevron}
      </Button>
    </Field>
  );
});
