import { afterEach, describe, expect, it } from "vitest";
import { ProviderSwitchSchema } from "@/protocol/messages";
import {
  ProviderSwitchError,
  captureProviderSwitch,
  failProviderSwitch,
  settleCommittedProviderSwitch,
  settleProviderSwitch,
  useProviderSwitch,
} from "./store";

const host = "switch-host";
const agent = "switch-agent";

function storedFailure() {
  return useProviderSwitch.getState().failures.get(JSON.stringify([host, agent]));
}

afterEach(() => {
  useProviderSwitch.getState().stage(host, agent, null);
});

describe("provider switch failures", () => {
  it("keeps structured diagnostics while returning the daemon message", () => {
    const cause = new Error("provider rejected switch");
    failProviderSwitch(host, agent, cause);
    const failure = storedFailure();
    expect(failure).toBeInstanceOf(ProviderSwitchError);
    expect(failure).toMatchObject({
      host,
      agent,
      phase: "message",
      message: "provider rejected switch",
      cause,
    });
  });

  it("records startup edit application failures with their phase", async () => {
    const sent = ProviderSwitchSchema.parse({ provider: "codex" });
    const edited = ProviderSwitchSchema.parse({ provider: "codex", model: "gpt-5" });
    useProviderSwitch.getState().stage(host, agent, edited);
    const message = await settleCommittedProviderSwitch(host, agent, sent, {
      applyAgentConfig: async () => {
        throw new Error("expected provider mismatch");
      },
    });
    expect(message).toBe("expected provider mismatch");
    expect(storedFailure()).toMatchObject({
      host,
      agent,
      phase: "apply-config",
      message: "expected provider mismatch",
    });
  });
});

describe("provider switch feature defaults", () => {
  it("stages fetched defaults once for the matching draft and preserves identity on repeat", () => {
    useProviderSwitch
      .getState()
      .stage(host, agent, ProviderSwitchSchema.parse({ provider: "codex", model: "gpt-5" }));

    useProviderSwitch.getState().stageFeatureDefaults(host, agent, "codex", { fast_mode: true });
    const captured = captureProviderSwitch(host, agent);
    expect(captured).toEqual({
      provider: "codex",
      model: "gpt-5",
      featureValues: { fast_mode: true },
    });

    useProviderSwitch.getState().stageFeatureDefaults(host, agent, "codex", { fast_mode: false });
    expect(captureProviderSwitch(host, agent)).toBe(captured);
    expect(captured?.featureValues).toEqual({ fast_mode: true });
  });

  it("does not overwrite explicit feature values, clears, other providers, or missing drafts", () => {
    const explicit = ProviderSwitchSchema.parse({
      provider: "codex",
      featureValues: { fast_mode: false },
    });
    useProviderSwitch.getState().stage(host, agent, explicit);
    useProviderSwitch.getState().stageFeatureDefaults(host, agent, "codex", { fast_mode: true });
    expect(captureProviderSwitch(host, agent)).toBe(explicit);

    const cleared = ProviderSwitchSchema.parse({ provider: "codex", featureValues: {} });
    useProviderSwitch.getState().stage(host, agent, cleared);
    useProviderSwitch.getState().stageFeatureDefaults(host, agent, "codex", { fast_mode: true });
    expect(captureProviderSwitch(host, agent)).toBe(cleared);

    const otherProvider = ProviderSwitchSchema.parse({ provider: "codex", model: "gpt-5" });
    useProviderSwitch.getState().stage(host, agent, otherProvider);
    useProviderSwitch.getState().stageFeatureDefaults(host, agent, "claude", { fast_mode: true });
    expect(captureProviderSwitch(host, agent)).toBe(otherProvider);

    useProviderSwitch.getState().stage(host, agent, null);
    useProviderSwitch.getState().stageFeatureDefaults(host, agent, "codex", { fast_mode: true });
    expect(captureProviderSwitch(host, agent)).toBeUndefined();
  });

  it("keeps settle identity behavior after feature defaults are staged", () => {
    const initial = ProviderSwitchSchema.parse({ provider: "codex" });
    useProviderSwitch.getState().stage(host, agent, initial);
    const sent = captureProviderSwitch(host, agent);
    useProviderSwitch.getState().stageFeatureDefaults(host, agent, "codex", { fast_mode: true });
    const staged = captureProviderSwitch(host, agent);
    expect(staged).not.toBe(sent);

    if (sent) settleProviderSwitch(host, agent, sent);
    expect(captureProviderSwitch(host, agent)).toBe(staged);

    if (staged) settleProviderSwitch(host, agent, staged);
    expect(captureProviderSwitch(host, agent)).toBeUndefined();
  });
});
