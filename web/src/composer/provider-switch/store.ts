import { create } from "zustand";
import type { ProviderSwitch } from "@/protocol/messages";

interface SwitchState {
  drafts: ReadonlyMap<string, ProviderSwitch>;
  stage: (host: string, agent: string, draft: ProviderSwitch | null) => void;
}
const key = (host: string, agent: string) => JSON.stringify([host, agent]);

// Drafts are local intent. Neither staging nor editing can start a provider.
export const useProviderSwitch = create<SwitchState>((set) => ({
  drafts: new Map(),
  stage: (host, agent, draft) =>
    set((state) => {
      const drafts = new Map(state.drafts);
      if (draft) drafts.set(key(host, agent), draft);
      else drafts.delete(key(host, agent));
      return { drafts };
    }),
}));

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
