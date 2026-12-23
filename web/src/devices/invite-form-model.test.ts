import { describe, expect, test, vi } from "vitest";
import { ACCESS_PERMISSION_PRESETS } from "@/protocol/messages";
import { parseConnectionOfferFromUrl } from "@/protocol/connection-offer";
import {
  INVITE_EXPIRES_IN_MS,
  MAX_NAME_LENGTH,
  openInviteForm,
  type InviteEndpoints,
  type InviteFormSeed,
} from "./invite-form-model";

function pairingUrl(input: { endpoint: string; useTls: boolean; label?: string }): string {
  const offer = {
    v: 2 as const,
    serverId: "srv_1",
    daemonPublicKeyB64: "key",
    relay: { endpoint: input.endpoint, useTls: input.useTls },
    ...(input.label ? { label: input.label } : {}),
  };
  const encoded = globalThis
    .btoa(JSON.stringify(offer))
    .replace(/\+/g, "-")
    .replace(/\//g, "_")
    .replace(/=+$/, "");
  return `https://app.example/#offer=${encoded}`;
}

function endpoints(overrides?: Partial<InviteEndpoints>): InviteEndpoints {
  return {
    admission: { protectionOff: false, relayRequiresAuth: true, passwordConfigured: false },
    relayEndpoints: [
      {
        endpointId: "relay_home",
        label: "Home VPS",
        pairingUrl: pairingUrl({
          endpoint: "relay.example:443",
          useTls: true,
          label: "Home VPS",
        }),
      },
    ],
    canEnableRelay: false,
    directEndpoints: [{ hostPort: "100.64.0.7:6777", useTls: false }],
    tailscaleEndpoint: null,
    ...overrides,
  };
}

function seed(overrides?: Partial<InviteFormSeed>): InviteFormSeed {
  return {
    currentAccountId: "owner",
    targetAccount: null,
    endpoints: endpoints(),
    ...overrides,
  };
}

function created(expiresAtMs = 600_000) {
  const base = 1_700_000_000_000;
  return {
    token: "byspace_inv_tok",
    invitation: {
      createdAt: new Date(base).toISOString(),
      expiresAt: new Date(base + expiresAtMs).toISOString(),
    },
  };
}

describe("invite form model", () => {
  test("my device creates an existing-account invite for the current account and shares the relay link", async () => {
    const createInvitation = vi.fn().mockResolvedValue(created());
    const model = openInviteForm(seed(), { createInvitation, now: () => 1_700_000_000_000 });
    expect(model.getState()).toMatchObject({
      step: "form",
      audience: "self",
      showAudience: true,
      showNameAndRole: false,
      connection: "relay:relay_home",
      recipient: null,
      canSubmit: true,
    });
    await model.submit();
    expect(createInvitation).toHaveBeenCalledWith({
      targetKind: "existing_account",
      targetAccountId: "owner",
      expiresInMs: INVITE_EXPIRES_IN_MS,
    });
    const state = model.getState();
    expect(state).toMatchObject({ step: "share", linkKind: "open", expired: false });
    if (state.step !== "share") throw new Error("expected share");
    expect(state.link).toContain("https://app.example/#offer=");
    expect(parseConnectionOfferFromUrl(state.link)?.invite).toBe("byspace_inv_tok");
    expect(parseConnectionOfferFromUrl(state.link)?.label).toBe("Home VPS");
    expect(state.expiry).toEqual({ unit: "minutes", count: 10 });
  });

  test("someone else validates the name and creates a new account with the picked role permissions", async () => {
    const createInvitation = vi.fn().mockResolvedValue(created());
    const model = openInviteForm(seed(), { createInvitation });
    model.setAudience("other");
    expect(model.getState()).toMatchObject({ showNameAndRole: true, canSubmit: true });
    await model.submit();
    expect(createInvitation).not.toHaveBeenCalled();
    expect(model.getState().nameError).toBe("required");

    model.setName("x".repeat(MAX_NAME_LENGTH + 1));
    await model.submit();
    expect(model.getState().nameError).toBe("tooLong");

    model.setName("Alice");
    model.setRole("collaborator");
    await model.submit();
    expect(createInvitation).toHaveBeenCalledWith({
      targetKind: "new_account",
      targetLabel: "Alice",
      targetPermissions: [...ACCESS_PERMISSION_PRESETS.collaborator],
      expiresInMs: INVITE_EXPIRES_IN_MS,
    });
    expect(model.getState()).toMatchObject({ recipient: "Alice", step: "share" });
  });

  test("choosing a direct connection shares a pasteable address link", async () => {
    const createInvitation = vi.fn().mockResolvedValue(created());
    const model = openInviteForm(seed(), { createInvitation });
    model.setConnection("direct");
    await model.submit();
    const state = model.getState();
    expect(state.step).toBe("share");
    if (state.step !== "share") throw new Error("expected share");
    expect(state.linkKind).toBe("paste");
    expect(state.link).toBe("tcp://100.64.0.7:6777?invite=byspace_inv_tok");
  });

  test("reports no link when the address disappears while the invite is created, and failed creates stay on form", async () => {
    let resolveCreate: ((value: ReturnType<typeof created>) => void) | undefined;
    const createInvitation = vi.fn(
      () =>
        new Promise<ReturnType<typeof created>>((resolve) => {
          resolveCreate = resolve;
        }),
    );
    const model = openInviteForm(seed(), { createInvitation });
    const submit = model.submit();
    expect(model.getState().step).toBe("creating");
    model.applyEndpoints(
      endpoints({ relayEndpoints: [], canEnableRelay: true, directEndpoints: [] }),
    );
    resolveCreate?.(created());
    await submit;
    expect(model.getState()).toMatchObject({
      step: "form",
      submitError: { kind: "noLink" },
      relayIsOff: true,
      canSubmit: false,
    });

    const failing = openInviteForm(seed(), {
      createInvitation: vi.fn().mockRejectedValue(new Error("host disconnected")),
    });
    await failing.submit();
    expect(failing.getState()).toMatchObject({
      step: "form",
      submitError: { kind: "failed", message: "host disconnected" },
    });
  });

  test("warns when an open route would admit uninvited owners and marks data loading states", () => {
    const model = openInviteForm(
      seed({
        endpoints: endpoints({
          admission: { protectionOff: true, relayRequiresAuth: false, passwordConfigured: false },
          relayEndpoints: [],
          canEnableRelay: true,
          directEndpoints: [],
        }),
      }),
      { createInvitation: vi.fn() },
    );
    model.setAudience("other");
    expect(model.getState()).toMatchObject({
      connection: "relay",
      relayIsOff: true,
      canSubmit: false,
      openRouteWarning: true,
      connections: [{ id: "relay", kind: "relay-enable" }],
    });
  });

  test("selects the first relay endpoint after relay is enabled", () => {
    const model = openInviteForm(
      seed({
        endpoints: endpoints({
          relayEndpoints: [],
          canEnableRelay: true,
          directEndpoints: [],
        }),
      }),
      { createInvitation: vi.fn() },
    );
    expect(model.getState()).toMatchObject({
      connection: "relay",
      relayIsOff: true,
      canSubmit: false,
    });
    model.applyEndpoints(endpoints());
    expect(model.getState()).toMatchObject({
      connection: "relay:relay_home",
      relayIsOff: false,
      connectionLost: null,
      canSubmit: true,
    });
  });

  test("chooses one relay endpoint and composes only that endpoint's link from one token", async () => {
    const createInvitation = vi.fn().mockResolvedValue(created());
    const model = openInviteForm(
      seed({
        endpoints: endpoints({
          relayEndpoints: [
            {
              endpointId: "relay_home",
              label: "Home VPS",
              pairingUrl: pairingUrl({
                endpoint: "relay-home.example:443",
                useTls: true,
                label: "Home VPS",
              }),
            },
            {
              endpointId: "relay_work",
              label: "Work",
              pairingUrl: pairingUrl({
                endpoint: "relay-work.example:8080",
                useTls: false,
                label: "Work",
              }),
            },
          ],
        }),
      }),
      { createInvitation },
    );
    expect(model.getState()).toMatchObject({
      connection: "relay:relay_home",
      connections: [
        { id: "relay:relay_home", kind: "relay", label: "Home VPS", endpointId: "relay_home" },
        { id: "relay:relay_work", kind: "relay", label: "Work", endpointId: "relay_work" },
        { id: "direct", kind: "direct" },
      ],
    });

    model.setConnection("relay:relay_work");
    await model.submit();
    expect(createInvitation).toHaveBeenCalledTimes(1);
    const state = model.getState();
    expect(state.step).toBe("share");
    if (state.step !== "share") throw new Error("expected share");
    const offer = parseConnectionOfferFromUrl(state.link);
    expect(offer?.invite).toBe("byspace_inv_tok");
    expect(offer?.label).toBe("Work");
    expect(offer?.relay).toEqual({ endpoint: "relay-work.example:8080", useTls: false });
  });

  test("times out the share step and supports creating a new invite", async () => {
    let now = 1_700_000_000_000;
    const model = openInviteForm(seed(), {
      createInvitation: vi.fn().mockResolvedValue(created(60_000)),
      now: () => now,
    });
    await model.submit();
    expect(model.getState()).toMatchObject({ step: "share", expired: false });
    now += 61_000;
    const before = model.getState();
    model.refresh();
    expect(model.getState()).not.toBe(before);
    const expiredState = model.getState();
    expect(expiredState.step).toBe("share");
    if (expiredState.step === "share") {
      expect(expiredState.expired).toBe(true);
    }
    model.startOver();
    expect(model.getState()).toMatchObject({ step: "form", submitError: null });
  });

  test("adding a device to a shared account targets that account and hides audience/name", async () => {
    const createInvitation = vi.fn().mockResolvedValue(created());
    const model = openInviteForm(
      seed({ targetAccount: { id: "acc_alice", label: "Alice", role: "collaborator" } }),
      { createInvitation },
    );
    expect(model.getState()).toMatchObject({
      showAudience: false,
      showNameAndRole: false,
      recipient: "Alice",
    });
    await model.submit();
    expect(createInvitation).toHaveBeenCalledWith({
      targetKind: "existing_account",
      targetAccountId: "acc_alice",
      expiresInMs: INVITE_EXPIRES_IN_MS,
    });
  });

  test("waits for endpoints and current account, and recovers from a lost connection", () => {
    const model = openInviteForm(seed({ currentAccountId: null, endpoints: null }), {
      createInvitation: vi.fn(),
    });
    expect(model.getState()).toMatchObject({ loading: true, canSubmit: false, connections: [] });
    model.applyCurrentAccount("owner");
    expect(model.getState().loading).toBe(true);
    model.applyEndpoints(endpoints());
    expect(model.getState()).toMatchObject({
      loading: false,
      connection: "relay:relay_home",
      canSubmit: true,
    });
    model.setConnection("direct");
    model.applyEndpoints(endpoints({ directEndpoints: [] }));
    expect(model.getState()).toMatchObject({
      connection: null,
      connectionLost: { id: "direct", kind: "direct" },
      canSubmit: false,
    });
  });
});
