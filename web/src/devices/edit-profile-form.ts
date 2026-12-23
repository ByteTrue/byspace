import { Buffer } from "buffer";
import { AccessAvatarSourceSchema } from "@/protocol/messages";

type AccessAvatarSource = { type: "default" } | { type: "upload"; data: string };
import { getErrorMessage } from "@/protocol/error-utils";

export const MAX_NAME_LENGTH = 128;

export interface EditProfileSnapshot {
  label: string;
  /** Null when the account has no image of its own. */
  avatarRevision: string | null;
  /** The image on screen today, if it has loaded. */
  currentAvatarUri: string | null;
}

interface ProfileSubmission {
  label: string | null;
  avatar: AccessAvatarSource | null;
}

export type ProfileFormError =
  | { scope: "avatar"; reason: "tooLarge" }
  | { scope: "name" | "avatar"; message: string };

export interface PickedImage {
  mimeType: string;
  readBytes(): Promise<Uint8Array>;
}

export interface ProfileHost {
  updateAccessAccount(input: { label: string }): Promise<unknown>;
  setAccessAccountAvatar(input: { source: AccessAvatarSource }): Promise<unknown>;
}

export interface EditProfileFormState {
  name: string;
  previewUri: string | null;
  canUseInitials: boolean;
  canSubmit: boolean;
  error: ProfileFormError | null;
}

export interface EditProfileForm {
  getState(): EditProfileFormState;
  subscribe(listener: () => void): () => void;
  setName(name: string): void;
  chooseImage(pick: () => Promise<PickedImage | null>): Promise<void>;
  useInitials(): void;
  save(host: ProfileHost): Promise<boolean>;
  setError(error: ProfileFormError | null): void;
}

type AvatarChoice =
  | { kind: "unchanged" }
  | { kind: "initials" }
  | { kind: "upload"; mimeType: string; data: string };

function validName(value: string): string | null {
  const trimmed = value.trim();
  if (trimmed.length === 0 || trimmed.length > MAX_NAME_LENGTH) return null;
  return trimmed;
}

export function openEditProfileForm(snapshot: EditProfileSnapshot): EditProfileForm {
  let name = snapshot.label;
  let savedLabel = snapshot.label;
  let choice: AvatarChoice = { kind: "unchanged" };
  let error: ProfileFormError | null = null;
  const listeners = new Set<() => void>();

  function deriveSubmission(): ProfileSubmission {
    const trimmed = validName(name);
    return {
      label: trimmed !== null && trimmed !== savedLabel ? trimmed : null,
      avatar: deriveAvatar(),
    };
  }

  function deriveAvatar(): AccessAvatarSource | null {
    if (choice.kind === "upload") return { type: "upload", data: choice.data };
    if (choice.kind === "initials") return { type: "default" };
    return null;
  }

  function derivePreview(): string | null {
    if (choice.kind === "upload") return `data:${choice.mimeType};base64,${choice.data}`;
    if (choice.kind === "initials") return null;
    return snapshot.currentAvatarUri;
  }

  function deriveState(): EditProfileFormState {
    const submission = deriveSubmission();
    const hasImage =
      choice.kind === "upload" || (choice.kind === "unchanged" && snapshot.avatarRevision !== null);
    return {
      name,
      previewUri: derivePreview(),
      canUseInitials: hasImage,
      canSubmit:
        validName(name) !== null && (submission.label !== null || submission.avatar !== null),
      error,
    };
  }

  function takeImage(mimeType: string, bytes: Uint8Array): void {
    const data = Buffer.from(bytes).toString("base64");
    if (!AccessAvatarSourceSchema.safeParse({ type: "upload", data }).success) {
      error = { scope: "avatar", reason: "tooLarge" };
      return;
    }
    choice = { kind: "upload", mimeType, data };
    error = null;
  }

  async function send(scope: "name" | "avatar", write: () => Promise<unknown>): Promise<boolean> {
    try {
      await write();
      return true;
    } catch (cause) {
      error = { scope, message: getErrorMessage(cause) };
      publish();
      return false;
    }
  }

  let state = deriveState();

  function publish(): void {
    state = deriveState();
    for (const listener of listeners) listener();
  }

  return {
    getState: () => state,
    subscribe: (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    setName: (next) => {
      name = next;
      error = null;
      publish();
    },
    chooseImage: async (pick) => {
      try {
        const file = await pick();
        if (file) takeImage(file.mimeType, await file.readBytes());
      } catch (cause) {
        error = { scope: "avatar", message: getErrorMessage(cause) };
      }
      publish();
    },
    useInitials: () => {
      choice = snapshot.avatarRevision === null ? { kind: "unchanged" } : { kind: "initials" };
      error = null;
      publish();
    },
    setError: (next) => {
      error = next;
      publish();
    },
    save: async (host) => {
      if (!state.canSubmit) return false;
      const { label, avatar } = deriveSubmission();
      error = null;
      publish();
      if (label !== null) {
        if (!(await send("name", () => host.updateAccessAccount({ label })))) return false;
        savedLabel = label;
        publish();
      }
      if (avatar !== null) {
        return send("avatar", () => host.setAccessAccountAvatar({ source: avatar }));
      }
      return true;
    },
  };
}
