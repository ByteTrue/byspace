import { useCallback, useMemo, useRef, useState, type ReactElement } from "react";
import { Folder } from "lucide-react";
import { Combobox, ComboboxItem, type ComboboxOption } from "@/widgets/combobox";
import { Field, FieldDescription, FieldLabel } from "@/ui/field";
import { Button } from "@/ui/button";
import { SelectFieldTrigger, SELECT_FIELD_BUTTON_CLASS } from "@/widgets/select-field";
import { shortenPath } from "@/lib/shorten-path";
import { pathBaseName } from "./options";
import { useDirectorySearch } from "./searches";

const LOCATION_LEADING_ICON = <Folder className="size-4 text-muted-foreground" />;

export function LocationField({
  hostId,
  value,
  suggestedDirectories,
  previewPath,
  disabled = false,
  onChange,
}: {
  hostId: string | null;
  value: string;
  suggestedDirectories: readonly string[];
  previewPath: string | null;
  disabled?: boolean;
  onChange: (location: string) => void;
}): ReactElement {
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const [open, setOpen] = useState(false);
  const [searchQuery, setSearchQuery] = useState("");
  const search = useDirectorySearch(hostId, searchQuery, open && Boolean(hostId));

  const options = useMemo<ComboboxOption[]>(() => {
    const trimmedQuery = searchQuery.trim();
    const paths = trimmedQuery ? search.items : suggestedDirectories;
    const seen = new Set<string>();
    const result: ComboboxOption[] = [];
    for (const rawPath of paths) {
      const path = rawPath.trim();
      if (!path || seen.has(path)) continue;
      seen.add(path);
      const short = shortenPath(path);
      const title = path === "~" ? "Home" : pathBaseName(path);
      result.push({
        id: path,
        label: title,
        description: short !== title ? short : undefined,
        kind: "directory",
      });
    }
    return result;
  }, [search.items, searchQuery, suggestedDirectories]);

  const handleOpen = useCallback(() => {
    setOpen(true);
  }, []);

  const handleOpenChange = useCallback((nextOpen: boolean) => {
    setOpen(nextOpen);
    if (!nextOpen) setSearchQuery("");
  }, []);

  const renderOption = useCallback(
    ({ option, selected }: { option: ComboboxOption; selected: boolean }) => (
      <ComboboxItem
        label={option.label}
        description={option.description}
        kind="directory"
        selected={selected}
        testID={`add-project-flow-path-${encodeURIComponent(option.id)}`}
      />
    ),
    [],
  );

  return (
    <Field className="gap-1.5">
      <FieldLabel>Location</FieldLabel>
      <Button
        ref={triggerRef}
        type="button"
        variant="outline"
        disabled={disabled}
        onClick={handleOpen}
        data-testid="add-project-flow-location"
        className={SELECT_FIELD_BUTTON_CLASS}
      >
        <SelectFieldTrigger
          label={shortenPath(value)}
          isPlaceholder={false}
          placeholder="Select folder..."
          leading={LOCATION_LEADING_ICON}
        />
      </Button>
      {previewPath ? (
        <FieldDescription className="font-mono text-xs" data-testid="add-project-flow-path-preview">
          {shortenPath(previewPath)}
        </FieldDescription>
      ) : null}
      <Combobox
        open={open}
        onOpenChange={handleOpenChange}
        anchorRef={triggerRef}
        options={options}
        value={value}
        onSelect={onChange}
        onSearchQueryChange={setSearchQuery}
        remoteSearch
        remoteSearchPending={search.pending}
        allowCustomValue
        customValuePrefix="Use"
        customValueKind="directory"
        title="Location"
        searchPlaceholder="Search or paste a path..."
        emptyText={
          search.error ?? (search.pending ? "Searching folders..." : "No matching folders")
        }
        renderOption={renderOption}
        desktopMinWidth={320}
      />
    </Field>
  );
}
