import { type ChangeEvent, useCallback } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/ui/button";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/ui/field";
import { Input } from "@/ui/input";
import type { McpHubSecretField } from "./mcp-hub-form-model";

// A write-only field: it shows whether the daemon holds a value, never the value. Typing replaces
// it, Clear removes it on save, and Undo returns to keeping it.
export function SecretField({
  id,
  label,
  description,
  field,
  error,
  disabled,
  onChange,
  onClear,
  onKeep,
}: {
  id: string;
  label: string;
  description?: string;
  field: McpHubSecretField;
  error: string | null;
  disabled: boolean;
  onChange: (value: string) => void;
  onClear: () => void;
  onKeep: () => void;
}) {
  const { t } = useTranslation();
  const change = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => onChange(event.target.value),
    [onChange],
  );
  let placeholder = t("settings.mcpHub.secret.notSet");
  if (field.action === "clear") {
    placeholder = t("settings.mcpHub.secret.willClear");
  } else if (field.stored) {
    placeholder = t("settings.mcpHub.secret.stored");
  }
  return (
    <Field data-invalid={error ? true : undefined}>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      {description ? <FieldDescription>{description}</FieldDescription> : null}
      <div className="flex items-center gap-2">
        <Input
          id={id}
          type="password"
          autoComplete="off"
          value={field.action === "replace" ? field.value : ""}
          placeholder={placeholder}
          aria-invalid={error ? true : undefined}
          disabled={disabled || field.action === "clear"}
          onChange={change}
        />
        {field.action !== "keep" ? (
          <Button variant="outline" disabled={disabled} onClick={onKeep}>
            {t("settings.mcpHub.secret.undo")}
          </Button>
        ) : null}
        {field.action === "keep" && field.stored ? (
          <Button variant="outline" disabled={disabled} onClick={onClear}>
            {t("settings.mcpHub.secret.clear")}
          </Button>
        ) : null}
      </div>
      {error ? <FieldError>{error}</FieldError> : null}
    </Field>
  );
}
