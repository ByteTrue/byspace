import { create } from "zustand";
import { z } from "zod";
import {
  ProviderSwitchSchema,
  type ProviderSwitch,
  type AgentConfigApply,
} from "@/protocol/messages";

export type ProviderSwitchPhase = "message" | "apply-config" | "restored";

export class ProviderSwitchError extends Error {
  constructor(
    readonly host: string,
    readonly agent: string,
    readonly phase: ProviderSwitchPhase,
    message: string,
    cause?: unknown,
  ) {
    super(message, { cause });
    this.name = "ProviderSwitchError";
  }
}

interface SwitchState {
  drafts: ReadonlyMap<string, ProviderSwitch>;
  failures: ReadonlyMap<string, ProviderSwitchError>;
  inFlight: ReadonlySet<string>;
  stage: (host: string, agent: string, draft: ProviderSwitch | null) => void;
  stageFeatureDefaults: (
    host: string,
    agent: string,
    provider: string,
    featureValues: unknown,
  ) => void;
}
const key = (host: string, agent: string) => JSON.stringify([host, agent]);
const identitySchema = z.tuple([z.string(), z.string()]);
const storageKey = "@byspace:provider-switch-drafts";
const savedSwitches = z.object({
  drafts: z.array(z.tuple([z.string(), ProviderSwitchSchema])),
  failures: z.array(z.tuple([z.string(), z.string()])),
});
function errorMessage(error: unknown) {
  return error instanceof Error ? error.message : String(error);
}
function failureError(
  host: string,
  agent: string,
  phase: ProviderSwitchPhase,
  error: unknown,
): ProviderSwitchError {
  if (error instanceof ProviderSwitchError) return error;
  return new ProviderSwitchError(host, agent, phase, errorMessage(error), error);
}
function loadSwitches() {
  try {
    const saved = savedSwitches.safeParse(
      JSON.parse(globalThis.sessionStorage?.getItem(storageKey) ?? "null"),
    );
    if (saved.success) {
      const failures = new Map<string, ProviderSwitchError>();
      for (const [id, message] of saved.data.failures) {
        const parsedIdentity = identitySchema.safeParse(JSON.parse(id));
        const [host, agent] = parsedIdentity.success ? parsedIdentity.data : ["", ""];
        failures.set(id, new ProviderSwitchError(host, agent, "restored", message));
      }
      return { drafts: new Map(saved.data.drafts), failures };
    }
  } catch {
    /* Storage can be unavailable; drafts still work in memory. */
  }
  return {
    drafts: new Map<string, ProviderSwitch>(),
    failures: new Map<string, ProviderSwitchError>(),
  };
}

// Drafts are local intent. Neither staging nor editing can start a provider.
export const useProviderSwitch = create<SwitchState>((set) => ({
  ...loadSwitches(),
  inFlight: new Set(),
  stage: (host, agent, draft) =>
    set((state) => {
      const id = key(host, agent);
      const drafts = new Map(state.drafts);
      const failures = new Map(state.failures);
      if (draft) drafts.set(id, draft);
      else {
        drafts.delete(id);
        failures.delete(id);
      }
      return { drafts, failures };
    }),
  // Fetched feature data can resolve after the provider is staged. Record its
  // defaults once for the same provider so a capture before send includes them.
  // Existing featureValues stay authoritative, including user edits and clears.
  stageFeatureDefaults: (host, agent, provider, featureValues) =>
    set((state) => {
      const id = key(host, agent);
      const draft = state.drafts.get(id);
      if (!draft || draft.provider !== provider || draft.featureValues !== undefined) return state;
      const next = ProviderSwitchSchema.parse({ ...draft, featureValues });
      const drafts = new Map(state.drafts);
      drafts.set(id, next);
      return { drafts };
    }),
}));

useProviderSwitch.subscribe((state, previous) => {
  if (state.drafts === previous.drafts && state.failures === previous.failures) return;
  try {
    globalThis.sessionStorage?.setItem(
      storageKey,
      JSON.stringify({
        drafts: [...state.drafts],
        failures: [...state.failures].map(([id, failure]) => [id, failure.message]),
      }),
    );
  } catch {
    /* Persistent outbox recovery remains separate from the staged selection. */
  }
});

export function captureProviderSwitch(host: string, agent: string) {
  return useProviderSwitch.getState().drafts.get(key(host, agent));
}

export function settleProviderSwitch(host: string, agent: string, sent: ProviderSwitch) {
  if (captureProviderSwitch(host, agent) === sent) {
    useProviderSwitch.getState().stage(host, agent, null);
  }
}

export function useStagedProviderSwitch(host: string, agent: string) {
  return useProviderSwitch((state) => state.drafts.get(key(host, agent)));
}

export function failProviderSwitch(host: string, agent: string, error: unknown) {
  const failure = failureError(host, agent, "message", error);
  useProviderSwitch.setState((state) => ({
    failures: new Map(state.failures).set(key(host, agent), failure),
  }));
}
export function useProviderSwitchFailure(host: string, agent: string) {
  return useProviderSwitch((state) => state.failures.get(key(host, agent))?.message);
}

export function beginProviderSwitch(host: string, agent: string) {
  useProviderSwitch.setState((state) => ({
    inFlight: new Set(state.inFlight).add(key(host, agent)),
  }));
}
export function endProviderSwitch(host: string, agent: string) {
  useProviderSwitch.setState((state) => {
    const next = new Set(state.inFlight);
    next.delete(key(host, agent));
    return { inFlight: next };
  });
}
export function providerSwitchBlocksQueue(host: string, agent: string) {
  const state = useProviderSwitch.getState();
  const id = key(host, agent);
  return state.inFlight.has(id) || state.failures.has(id);
}

// Edits made during startup target only the provider just committed. Forward
// them before releasing queued follow-ups; a rejected edit stays visible and
// holds the queue instead of silently running with the wrong settings.
export async function settleCommittedProviderSwitch(
  host: string,
  agent: string,
  sent: ProviderSwitch,
  client: {
    applyAgentConfig: (
      agent: string,
      config: AgentConfigApply,
      options?: { expectedProvider: string },
    ) => Promise<unknown>;
  },
) {
  settleProviderSwitch(host, agent, sent);
  const edited = captureProviderSwitch(host, agent);
  if (!edited || edited.provider !== sent.provider) return null;
  try {
    await client.applyAgentConfig(
      agent,
      {
        ...(edited.model ? { modelId: edited.model } : {}),
        ...(edited.modeId ? { modeId: edited.modeId } : {}),
        ...(edited.thinkingOptionId ? { thinkingOptionId: edited.thinkingOptionId } : {}),
        ...(edited.featureValues ? { featureValues: edited.featureValues } : {}),
      },
      { expectedProvider: sent.provider },
    );
    settleProviderSwitch(host, agent, edited);
    return null;
  } catch (error) {
    const failure = failureError(host, agent, "apply-config", error);
    useProviderSwitch.setState((state) => ({
      failures: new Map(state.failures).set(key(host, agent), failure),
    }));
    return failure.message;
  }
}
