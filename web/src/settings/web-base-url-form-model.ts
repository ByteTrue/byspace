import { toErrorMessage } from "@/lib/error-messages";

export type WebBaseUrlSavePhase =
  | { status: "idle" }
  | { status: "saving" }
  | { status: "saved" }
  | { status: "failed"; message: string };

export interface WebBaseUrlFormState {
  draft: string;
  normalized: string;
  invalid: boolean;
  canSubmit: boolean;
  phase: WebBaseUrlSavePhase;
}

export interface WebBaseUrlFormModel {
  getState(): WebBaseUrlFormState;
  subscribe(listener: () => void): () => void;
  setDraft(value: string): void;
  applyExternalValue(value: string): void;
  save(): Promise<void>;
}

export interface WebBaseUrlFormInput {
  initialValue: string;
  save(normalizedValue: string): Promise<void>;
}

function normalizeWebBaseUrl(value: string): string {
  return value.trim().replace(/\/+$/, "");
}

function isValidWebBaseUrl(value: string): boolean {
  if (!value) return true;
  try {
    const parsed = new URL(value);
    return (
      (parsed.protocol === "http:" || parsed.protocol === "https:") &&
      !parsed.search &&
      !parsed.hash
    );
  } catch {
    return false;
  }
}

export function openWebBaseUrlForm(input: WebBaseUrlFormInput): WebBaseUrlFormModel {
  const listeners = new Set<() => void>();
  let externalValue = input.initialValue;
  let draft = input.initialValue;
  let phase: WebBaseUrlSavePhase = { status: "idle" };

  function buildState(): WebBaseUrlFormState {
    const normalized = normalizeWebBaseUrl(draft);
    const invalid = !isValidWebBaseUrl(normalized);
    return {
      draft,
      normalized,
      invalid,
      canSubmit: !invalid && phase.status !== "saving",
      phase,
    };
  }

  let state = buildState();

  function publish(next: { draft?: string; phase?: WebBaseUrlSavePhase }): void {
    if (next.draft !== undefined) draft = next.draft;
    if (next.phase !== undefined) phase = next.phase;
    state = buildState();
    for (const listener of listeners) listener();
  }

  async function save(): Promise<void> {
    if (state.phase.status === "saving" || state.invalid) return;
    const value = state.normalized;
    publish({ phase: { status: "saving" } });
    try {
      await input.save(value);
      externalValue = value;
      publish({ draft: value, phase: { status: "saved" } });
    } catch (error) {
      publish({ phase: { status: "failed", message: toErrorMessage(error) } });
    }
  }

  function applyExternalValue(value: string): void {
    const previousNormalized = normalizeWebBaseUrl(externalValue);
    const nextNormalized = normalizeWebBaseUrl(value);
    if (nextNormalized === previousNormalized) {
      externalValue = value;
      return;
    }
    externalValue = value;
    if (phase.status === "saving") return;
    if (normalizeWebBaseUrl(draft) !== previousNormalized) return;
    draft = value;
    phase = { status: "idle" };
    state = buildState();
    for (const listener of listeners) listener();
  }

  return {
    getState: () => state,
    subscribe(listener) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    setDraft(value) {
      publish({ draft: value, phase: { status: "idle" } });
    },
    applyExternalValue,
    save,
  };
}
