import { describe, expect, test } from "vitest";
import type { ConnectionOffer } from "@/protocol/connection-offer";
import type { HostProfile } from "@/types/host-connection";
import { HostConfirmations } from "./host-confirmation";

function offer(overrides?: Partial<ConnectionOffer>): ConnectionOffer {
  return {
    v: 2,
    serverId: overrides?.serverId ?? "srv_a",
    daemonPublicKeyB64: overrides?.daemonPublicKeyB64 ?? "pk_abcdefghijklmnop",
    relay: {
      endpoint: overrides?.relay?.endpoint ?? "relay.example:443",
      useTls: overrides?.relay?.useTls ?? false,
    },
  };
}

function host(overrides?: Partial<HostProfile>): HostProfile {
  return {
    serverId: "srv_a",
    label: "Laptop",
    appearance: { color: "none", badgeDisplay: "auto" },
    lifecycle: {},
    connections: [
      {
        id: "relay:relay.example:443",
        type: "relay",
        relayEndpoint: "relay.example:443",
        useTls: false,
        daemonPublicKeyB64: "pk_abcdefghijklmnop",
      },
    ],
    preferredConnectionId: "relay:relay.example:443",
    createdAt: "2026-01-01T00:00:00.000Z",
    updatedAt: "2026-01-01T00:00:00.000Z",
    ...overrides,
  };
}

describe("HostConfirmations", () => {
  test("asks before adding a new host and resolves with the answer", async () => {
    const confirmations = new HostConfirmations();
    const subject = offer();
    const decision = confirmations.confirmLink(subject, []);
    expect(confirmations.getPending()).toMatchObject({ kind: "newHost", serverId: "srv_a" });
    const request = confirmations.getPending()!;
    confirmations.answer({ requestId: request.id, approved: true });
    await expect(decision).resolves.toBe(true);
    expect(confirmations.getPending()).toBeNull();
  });

  test("does not ask for a saved host reached by the same connection", async () => {
    const confirmations = new HostConfirmations();
    await expect(confirmations.confirmLink(offer(), [host()])).resolves.toBe(true);
    expect(confirmations.getPending()).toBeNull();
  });

  test("does not ask when another relay link adds a second route to the same host key", async () => {
    const confirmations = new HostConfirmations();
    const second = offer({
      relay: { endpoint: "relay-two.example:443", useTls: true },
    });
    await expect(confirmations.confirmLink(second, [host()])).resolves.toBe(true);
    expect(confirmations.getPending()).toBeNull();
  });

  test("warns when a link changes a saved host's daemon key", () => {
    const confirmations = new HostConfirmations();
    const decision = confirmations.confirmLink(
      offer({ daemonPublicKeyB64: "pk_other_key_123456" }),
      [host()],
    );
    expect(confirmations.getPending()).toMatchObject({
      kind: "keyChanged",
      savedLabel: "Laptop",
    });
    const request = confirmations.getPending()!;
    confirmations.answer({ requestId: request.id, approved: false });
    return expect(decision).resolves.toBe(false);
  });

  test("answers an older request as cancelled when a newer question arrives", async () => {
    const confirmations = new HostConfirmations();
    const first = confirmations.confirmLink(offer({ serverId: "srv_1" }), []);
    const second = confirmations.confirmLink(offer({ serverId: "srv_2" }), []);
    await expect(first).resolves.toBe(false);
    const pending = confirmations.getPending()!;
    expect(pending.serverId).toBe("srv_2");
    confirmations.answer({ requestId: pending.id, approved: true });
    await expect(second).resolves.toBe(true);
  });
});
