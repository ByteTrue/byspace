import { describe, expect, test } from "vitest";
import {
  CHIEF_EPHEMERAL_SESSION_LABEL,
  CHIEF_MAIN_SESSION_LABEL,
  CHIEF_SESSION_KEY_LABEL,
  getParentAgentIdFromLabels,
  getOpenAgentTabLabel,
  hasOpenAgentTab,
  isChiefEphemeralSession,
  isChiefMainSession,
  isDelegatedAgent,
  isOpenAgentTabLabel,
  isReservedAgentLabel,
  PARENT_AGENT_ID_LABEL,
} from "./agent-labels.js";

describe("agent label policy", () => {
  test("treats a non-empty parent agent label as delegation", () => {
    const labels = { [PARENT_AGENT_ID_LABEL]: " parent-agent \n" };

    expect(getParentAgentIdFromLabels(labels)).toBe("parent-agent");
    expect(isDelegatedAgent({ labels })).toBe(true);
  });

  test("ignores missing, empty, and non-string parent agent labels", () => {
    expect(isDelegatedAgent({ labels: {} })).toBe(false);
    expect(isDelegatedAgent({ labels: { [PARENT_AGENT_ID_LABEL]: "   " } })).toBe(false);
    expect(isDelegatedAgent({ labels: { [PARENT_AGENT_ID_LABEL]: 42 } })).toBe(false);
  });

  test("treats any true client-scoped open-tab label as open", () => {
    const desktopLabel = getOpenAgentTabLabel("desktop-client");
    const mobileLabel = getOpenAgentTabLabel("mobile-client");

    expect(hasOpenAgentTab({ [desktopLabel]: "false", [mobileLabel]: "true" })).toBe(true);
    expect(hasOpenAgentTab({ [desktopLabel]: "false", [mobileLabel]: "false" })).toBe(false);
    expect(hasOpenAgentTab({})).toBe(false);
  });

  test("reads the throwaway Chief marker from a label map or an agent", () => {
    expect(isChiefEphemeralSession({ [CHIEF_EPHEMERAL_SESSION_LABEL]: "true" })).toBe(true);
    expect(isChiefEphemeralSession({ [CHIEF_EPHEMERAL_SESSION_LABEL]: "1" })).toBe(true);
    expect(isChiefEphemeralSession({ labels: { [CHIEF_EPHEMERAL_SESSION_LABEL]: true } })).toBe(
      true,
    );
  });

  test("never takes an ordinary session for a throwaway Chief turn", () => {
    expect(isChiefEphemeralSession(null)).toBe(false);
    expect(isChiefEphemeralSession({})).toBe(false);
    expect(isChiefEphemeralSession({ labels: {} })).toBe(false);
    expect(isChiefEphemeralSession({ [CHIEF_EPHEMERAL_SESSION_LABEL]: "false" })).toBe(false);
    expect(isChiefEphemeralSession({ [CHIEF_MAIN_SESSION_LABEL]: "true" })).toBe(false);
    expect(isChiefEphemeralSession({ [CHIEF_SESSION_KEY_LABEL]: "tg:1" })).toBe(false);
    expect(isChiefEphemeralSession({ "byspace.chief-ephemeral-session": "true" })).toBe(false);
    expect(isChiefMainSession({ [CHIEF_MAIN_SESSION_LABEL]: "true" })).toBe(true);
    expect(isChiefMainSession({ [CHIEF_EPHEMERAL_SESSION_LABEL]: "true" })).toBe(false);
  });

  test("reserves the throwaway Chief marker so a client cannot label its own session", () => {
    expect(isReservedAgentLabel(CHIEF_EPHEMERAL_SESSION_LABEL)).toBe(true);
  });

  test("recognizes only client-scoped open-tab labels", () => {
    expect(isOpenAgentTabLabel(getOpenAgentTabLabel("client-a"))).toBe(true);
    expect(isOpenAgentTabLabel("byspace.open-agent-tab")).toBe(false);
    expect(isOpenAgentTabLabel("custom.open-agent-tab.client-a")).toBe(false);
  });
});
