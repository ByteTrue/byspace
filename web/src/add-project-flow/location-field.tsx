import { useCallback, useMemo, useRef, useState, type ReactElement } from "react";
import { Folder } from "lucide-react";
import { buildProjectPickerOptions } from "@/app/project-picker-options";
import { Combobox, ComboboxItem, type ComboboxOption } from "@/widgets/combobox";
import { Field, FieldLabel } from "@/ui/field";
import { Button } from "@/ui/button";
import { SelectFieldTrigger, SELECT_FIELD_BUTTON_CLASS } from "@/widgets/select-field";
import { shortenPath } from "@/lib/shorten-path";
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

  const pickerOptions = useMemo(
    () =>
      buildProjectPickerOptions({
        query: searchQuery,
        recommendedPaths: [value, ...suggestedDirectories.filter((path) => path !== value)],
        serverPaths: search.items,
      }),
    [search.items, searchQuery, suggestedDirectories, value],
  );
  const options = useMemo<ComboboxOption[]>(
    () =>
      pickerOptions.map((option) => ({
        id: option.path,
        label: shortenPath(option.path),
        description: option.kind === "path" ? "Use this folder" : undefined,
        kind: "directory",
      })),
    [pickerOptions],
  );
  const awaitingOptions = search.pending && pickerOptions[0]?.kind !== "path";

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
          label={shortenPath(previewPath ?? value)}
          isPlaceholder={false}
          placeholder="Select folder..."
          leading={LOCATION_LEADING_ICON}
        />
      </Button>
      <Combobox
        open={open}
        onOpenChange={handleOpenChange}
        anchorRef={triggerRef}
        options={options}
        value={value}
        onSelect={onChange}
        onSearchQueryChange={setSearchQuery}
        remoteSearch
        remoteSearchPending={awaitingOptions}
        title="Location"
        searchPlaceholder="Search folders or enter a path"
        emptyText={
          search.error ?? (search.pending ? "Searching folders..." : "No matching folders")
        }
        renderOption={renderOption}
        desktopMinWidth={320}
      />
    </Field>
  );
}
