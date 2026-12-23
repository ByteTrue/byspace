import type { RelayEndpoint } from "@/protocol/messages";
import { createRelayEndpointId, normalizeRelayEndpointAddress } from "@/protocol/relay-endpoints";

export type RelayEndpointFieldError = "required" | "invalid" | "duplicate" | null;

export interface RelayEndpointFormErrors {
  label: RelayEndpointFieldError;
  address: RelayEndpointFieldError;
  internalAddress: "invalid" | null;
}

export interface RelayEndpointFormState {
  label: string;
  address: string;
  useTls: boolean;
  internalAddress: string;
  internalUseTls: boolean;
  enabled: boolean;
  errors: RelayEndpointFormErrors;
  showErrors: boolean;
  canSubmit: boolean;
}

export interface RelayEndpointFormModel {
  getState(): RelayEndpointFormState;
  subscribe(listener: () => void): () => void;
  setLabel(value: string): void;
  setAddress(value: string): void;
  setUseTls(value: boolean): void;
  setInternalAddress(value: string): void;
  setInternalUseTls(value: boolean): void;
  setEnabled(value: boolean): void;
  submit(): RelayEndpoint | null;
}

interface FormSnapshot {
  endpoint: RelayEndpoint | null;
  existingEndpoints: readonly RelayEndpoint[];
}

interface Draft {
  label: string;
  address: string;
  useTls: boolean;
  internalAddress: string;
  internalUseTls: boolean;
  enabled: boolean;
  showErrors: boolean;
}

interface Derived {
  normalizedAddress: ReturnType<typeof normalizeRelayEndpointAddress> | null;
  normalizedInternal: ReturnType<typeof normalizeRelayEndpointAddress> | null;
  errors: RelayEndpointFormErrors;
}

function deriveDraft(draft: Draft, snapshot: FormSnapshot): Derived {
  const errors: RelayEndpointFormErrors = {
    label: null,
    address: null,
    internalAddress: null,
  };
  const label = draft.label.trim();
  if (!label) errors.label = "required";

  let normalizedAddress: Derived["normalizedAddress"] = null;
  const address = draft.address.trim();
  if (!address) {
    errors.address = "required";
  } else {
    try {
      normalizedAddress = normalizeRelayEndpointAddress(address, draft.useTls);
      const duplicate = snapshot.existingEndpoints.some(
        (endpoint) =>
          endpoint.id !== snapshot.endpoint?.id &&
          endpoint.address.toLowerCase() === normalizedAddress!.address.toLowerCase(),
      );
      if (duplicate) errors.address = "duplicate";
    } catch {
      errors.address = "invalid";
    }
  }

  let normalizedInternal: Derived["normalizedInternal"] = null;
  const internalAddress = draft.internalAddress.trim();
  if (internalAddress) {
    try {
      normalizedInternal = normalizeRelayEndpointAddress(internalAddress, draft.internalUseTls);
    } catch {
      errors.internalAddress = "invalid";
    }
  }
  return { normalizedAddress, normalizedInternal, errors };
}

export function openRelayEndpointForm(input: {
  endpoint?: RelayEndpoint | null;
  existingEndpoints: readonly RelayEndpoint[];
}): RelayEndpointFormModel {
  const snapshot: FormSnapshot = {
    endpoint: input.endpoint ?? null,
    existingEndpoints: input.existingEndpoints,
  };
  const generatedId = createRelayEndpointId();
  const listeners = new Set<() => void>();
  let draft: Draft = {
    label: snapshot.endpoint?.label ?? "",
    address: snapshot.endpoint?.address ?? "",
    useTls: snapshot.endpoint?.useTls ?? true,
    internalAddress: snapshot.endpoint?.internalAddress ?? "",
    internalUseTls: snapshot.endpoint?.internalUseTls ?? false,
    enabled: snapshot.endpoint?.enabled ?? true,
    showErrors: false,
  };

  function buildState(): RelayEndpointFormState {
    const derived = deriveDraft(draft, snapshot);
    const canSubmit =
      derived.errors.label === null &&
      derived.errors.address === null &&
      derived.errors.internalAddress === null;
    return {
      ...draft,
      errors: derived.errors,
      canSubmit,
    };
  }

  let state = buildState();

  function publish(next: Partial<Draft>): void {
    draft = { ...draft, ...next };
    state = buildState();
    for (const listener of listeners) listener();
  }

  function endpointFromState(): RelayEndpoint | null {
    const derived = deriveDraft(draft, snapshot);
    if (
      derived.errors.label !== null ||
      derived.errors.address !== null ||
      derived.errors.internalAddress !== null ||
      !derived.normalizedAddress
    ) {
      return null;
    }
    return {
      id: snapshot.endpoint?.id ?? generatedId,
      label: draft.label.trim(),
      address: derived.normalizedAddress.address,
      useTls: derived.normalizedAddress.useTls,
      internalAddress: derived.normalizedInternal?.address ?? null,
      internalUseTls: derived.normalizedInternal?.useTls ?? null,
      enabled: draft.enabled,
    };
  }

  return {
    getState: () => state,
    subscribe(listener) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    setLabel: (label) => publish({ label }),
    setAddress: (address) => publish({ address }),
    setUseTls: (useTls) => publish({ useTls }),
    setInternalAddress: (internalAddress) => publish({ internalAddress }),
    setInternalUseTls: (internalUseTls) => publish({ internalUseTls }),
    setEnabled: (enabled) => publish({ enabled }),
    submit() {
      if (!draft.showErrors) publish({ showErrors: true });
      return endpointFromState();
    },
  };
}
