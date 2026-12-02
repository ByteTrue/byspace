import {
  useCallback,
  type ChangeEvent,
  type KeyboardEvent as ReactKeyboardEvent,
  type ReactElement,
  type RefObject,
} from "react";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/ui/field";
import { Input } from "@/ui/input";
import type { AddProjectHost } from "./model";
import { joinDirectoryPath, validateNewFolderName } from "./options";
import { LocationField } from "./location-field";
import type { TabView } from "./tab-view";

export interface NewFolderTabView extends TabView {
  nameError: string | null;
  hostNotice: string | null;
  previewPath: string | null;
}

export function useNewFolderTab({
  host,
  name,
  location,
  createDirectory,
}: {
  host: AddProjectHost | null;
  name: string;
  location: string;
  createDirectory: (input: { parentDirectory: string; name: string }) => void;
}): NewFolderTabView {
  const canCreate = Boolean(host && host.online && host.canCreateDirectory);
  const trimmedName = name.trim();
  const validationError = validateNewFolderName(name);
  const nameError = name.length > 0 ? validationError : null;
  const previewPath =
    validationError === null && location.trim() ? joinDirectoryPath(location, trimmedName) : null;
  let hostNotice: string | null = null;
  if (!host) {
    hostNotice = "Connect a host to create a folder";
  } else if (!host.online) {
    hostNotice = `${host.label} is offline`;
  } else if (!host.canCreateDirectory) {
    hostNotice = `Update ${host.label} to create folders`;
  }

  const canSubmit = Boolean(canCreate && validationError === null && location.trim());
  const submit = useCallback(() => {
    if (!canCreate || validationError !== null || !location.trim()) return;
    createDirectory({ parentDirectory: location, name: trimmedName });
  }, [canCreate, createDirectory, location, trimmedName, validationError]);

  return {
    activeIndex: -1,
    nameError,
    hostNotice,
    previewPath,
    submitLabel: "Create project",
    canSubmit,
    submit,
  };
}

export function NewFolderTab({
  hostId,
  view,
  name,
  location,
  suggestedDirectories,
  disabled,
  inputRef,
  onNameChange,
  onLocationChange,
  onSubmit,
}: {
  hostId: string | null;
  view: NewFolderTabView;
  name: string;
  location: string;
  suggestedDirectories: readonly string[];
  disabled: boolean;
  inputRef: RefObject<HTMLInputElement | null>;
  onNameChange: (name: string) => void;
  onLocationChange: (location: string) => void;
  onSubmit: () => void;
}): ReactElement {
  const handleChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      onNameChange(event.target.value);
    },
    [onNameChange],
  );
  const handleKeyDown = useCallback(
    (event: ReactKeyboardEvent<HTMLInputElement>) => {
      if (event.key === "Enter" && !event.shiftKey) {
        event.preventDefault();
        onSubmit();
      }
    },
    [onSubmit],
  );

  let feedback: ReactElement | null = null;
  if (view.nameError) {
    feedback = (
      <FieldError data-testid="add-project-flow-name-field-error">{view.nameError}</FieldError>
    );
  } else if (view.hostNotice) {
    feedback = <FieldDescription>{view.hostNotice}</FieldDescription>;
  }

  return (
    <div className="flex flex-col gap-3.5" data-testid="add-project-flow-page-new-directory-name">
      <Field className="gap-1.5" data-invalid={Boolean(view.nameError)}>
        <FieldLabel htmlFor="add-project-flow-input">Folder name</FieldLabel>
        <Input
          ref={inputRef}
          id="add-project-flow-input"
          value={name}
          onChange={handleChange}
          onKeyDown={handleKeyDown}
          placeholder="my-project"
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
          disabled={disabled}
          aria-label="Folder name"
          aria-invalid={Boolean(view.nameError)}
          data-testid="add-project-flow-input"
        />
        {feedback}
      </Field>
      <LocationField
        hostId={hostId}
        value={location}
        suggestedDirectories={suggestedDirectories}
        previewPath={view.previewPath}
        disabled={disabled}
        onChange={onLocationChange}
      />
    </div>
  );
}
