import {
  type ChangeEvent,
  type KeyboardEvent,
  type ReactElement,
  useCallback,
  useMemo,
  useRef,
} from "react";
import { Search, X } from "lucide-react";
import { cn } from "cn";
import { mergeRefs } from "@/platform/compose";
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from "@/ui/input-group";
import { ICON_SIZE } from "@/styles/theme";

export interface SearchFieldProps {
  ref?: React.Ref<HTMLInputElement>;
  value: string;
  onChangeText: (value: string) => void;
  placeholder: string;
  accessibilityLabel?: string;
  clearAccessibilityLabel?: string;
  disabled?: boolean;
  fullWidth?: boolean;
  size?: "sm" | "md";
  variant?: "default" | "card";
  clearOnEscape?: boolean;
  testID?: string;
  clearTestID?: string;
}

export function SearchField({
  ref,
  value,
  onChangeText,
  placeholder,
  accessibilityLabel,
  clearAccessibilityLabel = "Clear search",
  disabled = false,
  fullWidth = false,
  size = "md",
  variant = "default",
  clearOnEscape = false,
  testID,
  clearTestID,
}: SearchFieldProps): ReactElement {
  const inputRef = useRef<HTMLInputElement | null>(null);
  const handleChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      onChangeText(event.target.value);
    },
    [onChangeText],
  );
  const handleClear = useCallback(() => {
    onChangeText("");
    inputRef.current?.focus();
  }, [onChangeText]);
  const handleKeyDown = useCallback(
    (event: KeyboardEvent<HTMLInputElement>) => {
      if (clearOnEscape && event.key === "Escape" && value.length > 0) {
        event.preventDefault();
        event.stopPropagation();
        onChangeText("");
      }
    },
    [clearOnEscape, onChangeText, value.length],
  );
  const assignInputRef = useMemo(() => mergeRefs(inputRef, ref), [ref]);

  return (
    <InputGroup
      data-testid={testID ? `${testID}-container` : undefined}
      className={cn(
        "min-w-0 flex-1",
        !fullWidth && "max-w-[420px]",
        size === "sm" && "h-7",
        variant === "card" && "h-[46px] rounded-lg",
      )}
    >
      <InputGroupAddon>
        <Search size={ICON_SIZE.sm} className="text-muted-foreground" />
      </InputGroupAddon>
      <InputGroupInput
        ref={assignInputRef}
        value={value}
        onChange={handleChange}
        onKeyDown={clearOnEscape ? handleKeyDown : undefined}
        placeholder={placeholder}
        aria-label={accessibilityLabel ?? placeholder}
        disabled={disabled}
        autoCapitalize="none"
        autoCorrect="off"
        data-testid={testID}
        className={cn(size === "sm" && "text-xs")}
      />
      {value.length > 0 && !disabled ? (
        <InputGroupAddon align="inline-end">
          <InputGroupButton
            type="button"
            variant="ghost"
            size="icon-xs"
            onClick={handleClear}
            aria-label={clearAccessibilityLabel}
            data-testid={clearTestID}
          >
            <X size={ICON_SIZE.sm} />
          </InputGroupButton>
        </InputGroupAddon>
      ) : null}
    </InputGroup>
  );
}
