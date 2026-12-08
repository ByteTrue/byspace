import { type ChangeEvent, useCallback } from "react";
import { ChevronRight, Plus, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import { Button } from "@/ui/button";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/ui/collapsible";
import { Field, FieldError, FieldLabel } from "@/ui/field";
import { Input } from "@/ui/input";
import type { McpHubHeaderError, McpHubHeaderRow } from "./mcp-hub-headers";

// Custom request headers behind an "Advanced" disclosure, open from the start when any are
// stored. A stored header shows its name and keeps its value until one is typed.
export function McpHubHeadersField({
  idPrefix,
  rows,
  disabled,
  onAdd,
  onNameChange,
  onValueChange,
  onRemove,
}: {
  idPrefix: string;
  rows: McpHubHeaderRow[];
  disabled: boolean;
  onAdd: () => void;
  onNameChange: (id: string, name: string) => void;
  onValueChange: (id: string, value: string) => void;
  onRemove: (id: string) => void;
}) {
  const { t } = useTranslation();
  const storedCount = rows.filter((row) => row.stored).length;
  return (
    <Collapsible defaultOpen={storedCount > 0}>
      <CollapsibleTrigger asChild>
        <Button variant="ghost" size="sm" className="group/advanced -ml-2 self-start">
          <ChevronRight className="transition-transform group-data-[state=open]/advanced:rotate-90" />
          {t("settings.mcpHub.headers.advanced")}
        </Button>
      </CollapsibleTrigger>
      <CollapsibleContent className="flex flex-col gap-2 pt-2">
        <FieldLabel>{t("settings.mcpHub.headers.title")}</FieldLabel>
        {rows.map((row) => (
          <HeaderRow
            key={row.id}
            idPrefix={idPrefix}
            row={row}
            disabled={disabled}
            onNameChange={onNameChange}
            onValueChange={onValueChange}
            onRemove={onRemove}
          />
        ))}
        <Button
          variant="outline"
          size="sm"
          className="self-start"
          disabled={disabled}
          onClick={onAdd}
          data-testid={`${idPrefix}-add-header`}
        >
          <Plus />
          {t("settings.mcpHub.headers.add")}
        </Button>
      </CollapsibleContent>
    </Collapsible>
  );
}

function HeaderRow({
  idPrefix,
  row,
  disabled,
  onNameChange,
  onValueChange,
  onRemove,
}: {
  idPrefix: string;
  row: McpHubHeaderRow;
  disabled: boolean;
  onNameChange: (id: string, name: string) => void;
  onValueChange: (id: string, value: string) => void;
  onRemove: (id: string) => void;
}) {
  const { t } = useTranslation();
  const changeName = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => onNameChange(row.id, event.target.value),
    [onNameChange, row.id],
  );
  const changeValue = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => onValueChange(row.id, event.target.value),
    [onValueChange, row.id],
  );
  const remove = useCallback(() => onRemove(row.id), [onRemove, row.id]);
  const error = headerErrorText(row.error, t);
  const placeholder = row.stored
    ? t("settings.mcpHub.secret.stored")
    : t("settings.mcpHub.headers.value");
  return (
    <Field data-invalid={error ? true : undefined}>
      <div className="flex items-center gap-2">
        <Input
          id={`${idPrefix}-header-${row.id}-name`}
          className="w-2/5"
          aria-label={t("settings.mcpHub.headers.name")}
          placeholder={t("settings.mcpHub.headers.name")}
          autoComplete="off"
          value={row.name}
          readOnly={row.stored}
          disabled={disabled}
          aria-invalid={error ? true : undefined}
          onChange={changeName}
        />
        <Input
          id={`${idPrefix}-header-${row.id}-value`}
          type="password"
          aria-label={t("settings.mcpHub.headers.value")}
          placeholder={placeholder}
          autoComplete="off"
          value={row.value}
          disabled={disabled}
          aria-invalid={error ? true : undefined}
          onChange={changeValue}
        />
        <Button
          variant="ghost"
          size="icon"
          aria-label={t("settings.mcpHub.headers.remove", { name: row.name.trim() })}
          disabled={disabled}
          onClick={remove}
        >
          <X />
        </Button>
      </div>
      {error ? <FieldError>{error}</FieldError> : null}
    </Field>
  );
}

function headerErrorText(error: McpHubHeaderError | null, t: TFunction): string | null {
  switch (error) {
    case "required":
      return t("settings.mcpHub.headers.required");
    case "invalidHeaderName":
      return t("settings.mcpHub.headers.invalidName");
    case "duplicateHeader":
      return t("settings.mcpHub.headers.duplicate");
    case null:
      return null;
  }
}
