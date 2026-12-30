import { SettingsRow } from "@/components/settings";
import { Button } from "@/ui/button";
import { useCopyFeedback } from "./use-copy-feedback";

// A pressable row truncates its title and suppresses text selection. On failure
// put the full value in the wrapping hint and give retry its own button.
export function copyValueText(value: string, hint: string, error?: string) {
  if (!error) return { label: value, hint };
  return {
    label: hint,
    hint: (
      <>
        <span className="block select-all break-all font-mono">{value}</span>
        <span role="alert" className="block text-sm text-destructive">
          {error}
        </span>
      </>
    ),
  };
}

export function CopyValueRow({
  value,
  hint,
  testID,
}: {
  value: string;
  hint: string;
  testID: string;
}) {
  const copy = useCopyFeedback(value);
  return (
    <SettingsRow
      {...copyValueText(value, hint, copy.error)}
      onPress={copy.error ? undefined : copy.copy}
      disabled={copy.pending}
      testID={testID}
    >
      {copy.error ? (
        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={copy.copy}
          data-testid={`${testID}-copy`}
        >
          {copy.label}
        </Button>
      ) : (
        <span aria-live="polite" className="text-sm text-muted-foreground">
          {copy.label}
        </span>
      )}
    </SettingsRow>
  );
}
