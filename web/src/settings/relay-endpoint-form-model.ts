import type { RelayEndpoint } from "@/protocol/messages";
import {
  createRelayEndpointId,
  normalizeRelayEndpointAddress,
  relayEndpointNeedsHttpsWarning,
  type NormalizedRelayAddress,
} from "@/hosts/relay-endpoints";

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
  insecureWarning: boolean;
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
  normalizedAddress: NormalizedRelayAddress | null;
  normalizedInternal: NormalizedRelayAddress | null;
  insecureWarning: boolean;
  errors: RelayEndpointFormErrors;
}

function deriveDraft(draft: Draft, snapshot: FormSnapshot): Derived {
  const errors: RelayEndpointFormErrors = {
    label: null,
    address: null,
    internalAddress: null,
  };
  if (!draft.label.trim()) errors.label = "required";

  let normalizedAddress: NormalizedRelayAddress | null = null;
  const address = draft.address.trim();
  if (!address) {
    errors.address = "required";
  } else {
    try {
      const normalized = normalizeRelayEndpointAddress(address, draft.useTls);
      normalizedAddress = normalized;
      const duplicate = snapshot.existingEndpoints.some(
        (endpoint) =>
          endpoint.id !== snapshot.endpoint?.id &&
          endpoint.address.toLowerCase() === normalized.address.toLowerCase(),
      );
      if (duplicate) errors.address = "duplicate";
    } catch {
      errors.address = "invalid";
    }
  }

  let normalizedInternal: NormalizedRelayAddress | null = null;
  const internalAddress = draft.internalAddress.trim();
  if (internalAddress) {
    try {
      normalizedInternal = normalizeRelayEndpointAddress(internalAddress, draft.internalUseTls);
    } catch {
      errors.internalAddress = "invalid";
    }
  }
  return {
    normalizedAddress,
    normalizedInternal,
    insecureWarning: normalizedAddress ? relayEndpointNeedsHttpsWarning(normalizedAddress) : false,
    errors,
  };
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
  let derived = deriveDraft(draft, snapshot);

  function buildState(): RelayEndpointFormState {
    derived = deriveDraft(draft, snapshot);
    const canSubmit =
      derived.errors.label === null &&
      derived.errors.address === null &&
      derived.errors.internalAddress === null;
    return {
      ...draft,
      insecureWarning: derived.insecureWarning,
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
    if (
      !state.canSubmit ||
      derived.errors.label !== null ||
      derived.errors.address !== null ||
      derived.errors.internalAddress !== null ||
      derived.normalizedAddress === null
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
