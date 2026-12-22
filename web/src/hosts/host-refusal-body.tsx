import { useCallback } from "react";
import { useTranslation } from "react-i18next";
import { Alert, AlertDescription, AlertTitle } from "@/ui/alert";
import { Button } from "@/ui/button";
import {
  getHostRefusalActionLabel,
  type HostRefusalAction,
  type HostRefusalPresentation,
} from "@/hosts/host-refusal";

export function HostRefusalBody({
  presentation,
  centered = false,
  testIDPrefix,
}: {
  presentation: HostRefusalPresentation;
  centered?: boolean;
  numberOfLines?: number;
  testIDPrefix?: string;
}) {
  if (!presentation.description && !presentation.hostMessage) return null;
  const bodyClassName = centered
    ? "flex flex-col items-center gap-1 text-center"
    : "flex flex-col gap-1";
  const textClassName = centered
    ? "text-sm leading-[normal] text-muted-foreground"
    : "text-sm leading-[normal] text-muted-foreground";
  return (
    <div className={bodyClassName}>
      {presentation.description ? (
        <span
          className={textClassName}
          data-testid={testIDPrefix ? `${testIDPrefix}-description` : undefined}
        >
          {presentation.description}
        </span>
      ) : null}
      {presentation.hostMessage ? (
        <span
          className={textClassName}
          data-testid={testIDPrefix ? `${testIDPrefix}-host-message` : undefined}
        >
          {presentation.hostMessage}
        </span>
      ) : null}
    </div>
  );
}

function FollowUpButton({
  action,
  onAction,
  size = "sm",
  disabled,
  testID,
}: {
  action: HostRefusalAction;
  onAction: (action: HostRefusalAction) => void;
  size?: "sm" | "default";
  disabled?: boolean;
  testID?: string;
}) {
  const { t } = useTranslation();
  const handlePress = useCallback(() => onAction(action), [action, onAction]);
  return (
    <Button
      variant="outline"
      size={size}
      type="button"
      onClick={handlePress}
      disabled={disabled}
      data-testid={testID}
    >
      {getHostRefusalActionLabel(action, t)}
    </Button>
  );
}

/** The refusal's actions after the primary one, in the order the presentation ranks them. */
export function HostRefusalFollowUps({
  presentation,
  onAction,
  size = "sm",
  disabled,
  testIDPrefix,
}: {
  presentation: HostRefusalPresentation;
  onAction: (action: HostRefusalAction) => void;
  size?: "sm" | "default";
  disabled?: boolean;
  testIDPrefix?: string;
}) {
  return (
    <>
      {presentation.secondaryActions.map((action) => (
        <FollowUpButton
          key={action.kind}
          action={action}
          onAction={onAction}
          size={size}
          disabled={disabled}
          testID={testIDPrefix ? `${testIDPrefix}-secondary-${action.kind}` : undefined}
        />
      ))}
    </>
  );
}

/** Inline refusal alert without action buttons (used in pairing sheets). */
export function HostRefusalInlineAlert({
  presentation,
  testID,
}: {
  presentation: HostRefusalPresentation;
  testID?: string;
}) {
  const hasBody = presentation.description !== null || presentation.hostMessage !== null;
  return (
    <Alert variant="destructive" data-testid={testID}>
      <AlertTitle>{presentation.title}</AlertTitle>
      {hasBody ? (
        <AlertDescription>
          <HostRefusalBody presentation={presentation} numberOfLines={3} testIDPrefix={testID} />
        </AlertDescription>
      ) : null}
    </Alert>
  );
}
