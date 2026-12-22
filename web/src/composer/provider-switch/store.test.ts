import { afterEach, describe, expect, it } from "vitest";
import { ProviderSwitchSchema } from "@/protocol/messages";
import {
  ProviderSwitchError,
  failProviderSwitch,
  settleCommittedProviderSwitch,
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
