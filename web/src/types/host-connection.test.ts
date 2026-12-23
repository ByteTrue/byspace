import { describe, expect, it } from "vitest";
import { defaultHostAppearance } from "@/hosts/appearance";
import {
  hostConnectionUri,
  normalizeStoredHostProfile,
  orderHostsLocalFirst,
  preferConnectionInProfiles,
  resolveActiveHostServerId,
  upsertHostConnectionInProfiles,
  type HostConnection,
  type HostProfile,
} from "./host-connection";

function makeHost(serverId: string): HostProfile {
  return {
    serverId,
    label: serverId,
    appearance: defaultHostAppearance(),
    lifecycle: {},
    connections: [],
    preferredConnectionId: null,
    createdAt: "2026-01-01T00:00:00.000Z",
    updatedAt: "2026-01-01T00:00:00.000Z",
  };
}

describe("orderHostsLocalFirst", () => {
  it("moves the local host to the first position", () => {
    const remote = makeHost("srv_remote");
    const local = makeHost("srv_local");
    const anotherRemote = makeHost("srv_another_remote");

    expect(orderHostsLocalFirst([remote, local, anotherRemote], "srv_local")).toEqual([
      local,
      remote,
      anotherRemote,
    ]);
  });

  it("preserves host order when the local host is missing", () => {
    const hosts = [makeHost("srv_remote"), makeHost("srv_another_remote")];

    expect(orderHostsLocalFirst(hosts, "srv_local")).toBe(hosts);
  });

  it("preserves host order when there is no local host", () => {
    const hosts = [makeHost("srv_remote"), makeHost("srv_another_remote")];

    expect(orderHostsLocalFirst(hosts, null)).toBe(hosts);
  });
});

describe("normalizeStoredHostProfile", () => {
  it("loads direct TCP connections stored before TLS and password fields existed", () => {
    const profile = normalizeStoredHostProfile({
      serverId: "srv_old",
      label: "Old Host",
      connections: [
        {
          id: "direct:127.0.0.1:6767",
          type: "directTcp",
          endpoint: "127.0.0.1:6767",
        },
      ],
      preferredConnectionId: "direct:127.0.0.1:6767",
      createdAt: "2026-01-01T00:00:00.000Z",
      updatedAt: "2026-01-02T00:00:00.000Z",
    });

    expect(profile).not.toBeNull();
    expect(profile?.connections[0]).toEqual({
      id: "direct:localhost:6767",
      type: "directTcp",
      endpoint: "localhost:6767",
      useTls: false,
    });
    expect(profile?.connections[0]).not.toHaveProperty("password");
  });

  it("preserves legacy relay ids when TLS is absent", () => {
    const profile = normalizeStoredHostProfile({
      serverId: "srv_relay",
      connections: [
        {
          id: "relay:relay.example.com:80",
          type: "relay",
          relayEndpoint: "relay.example.com:80",
          daemonPublicKeyB64: "pubkey",
        },
      ],
    });

    expect(profile?.connections[0]).toEqual({
      id: "relay:relay.example.com:80",
      type: "relay",
      relayEndpoint: "relay.example.com:80",
      daemonPublicKeyB64: "pubkey",
    });
  });

  it("namespaces relay ids only when TLS is true", () => {
    const profile = normalizeStoredHostProfile({
      serverId: "srv_relay",
      connections: [
        {
          id: "relay:relay.example.com:443",
          type: "relay",
          relayEndpoint: "relay.example.com:443",
          useTls: true,
          daemonPublicKeyB64: "pubkey",
        },
      ],
    });

    expect(profile?.connections[0]).toEqual({
      id: "relay:wss:relay.example.com:443",
      type: "relay",
      relayEndpoint: "relay.example.com:443",
      useTls: true,
      daemonPublicKeyB64: "pubkey",
    });
  });

  it("round-trips a relay route display label through its connection URI", () => {
    const profile = normalizeStoredHostProfile({
      serverId: "srv_relay",
      connections: [
        {
          id: "relay:wss:relay.example.com:443",
          type: "relay",
          relayEndpoint: "relay.example.com:443",
          useTls: true,
          daemonPublicKeyB64: "pubkey",
          label: "Home VPS",
        },
      ],
    });
    const connection = profile?.connections[0];
    expect(connection).toBeDefined();
    expect(hostConnectionUri(connection!, "srv_relay")).toBe(
      "relay://relay.example.com:443/srv_relay?key=pubkey&ssl=true&label=Home+VPS",
    );
  });

  it("preserves a relay route display label", () => {
    const profile = normalizeStoredHostProfile({
      serverId: "srv_relay",
      connections: [
        {
          id: "relay:wss:relay.example.com:443",
          type: "relay",
          relayEndpoint: "relay.example.com:443",
          useTls: true,
          daemonPublicKeyB64: "pubkey",
          label: "Home VPS",
        },
      ],
    });

    expect(profile?.connections[0]).toMatchObject({ label: "Home VPS" });
  });

  it("gives a host stored before appearance existed the default appearance", () => {
    const profile = normalizeStoredHostProfile({
      serverId: "srv_old",
      connections: [{ id: "direct:localhost:6777", type: "directTcp", endpoint: "localhost:6777" }],
    });

    expect(profile?.appearance).toEqual({ color: "none", badgeDisplay: "auto" });
  });

  it("rejects a stored profile with an invalid badge display", () => {
    const profile = normalizeStoredHostProfile({
      serverId: "srv_legacy_appearance",
      appearance: { color: "teal", badgeDisplay: null },
      connections: [{ id: "direct:localhost:6777", type: "directTcp", endpoint: "localhost:6777" }],
    });

    expect(profile).toBeNull();
  });

  it("loads a stored appearance the user chose", () => {
    const profile = normalizeStoredHostProfile({
      serverId: "srv_new",
      appearance: { color: "teal", badgeDisplay: "icon" },
      connections: [{ id: "direct:localhost:6777", type: "directTcp", endpoint: "localhost:6777" }],
    });

    expect(profile?.appearance).toEqual({ color: "teal", badgeDisplay: "icon" });
  });
});

describe("upsertHostConnectionInProfiles", () => {
  const connection: HostConnection = {
    id: "direct:localhost:6777",
    type: "directTcp",
    endpoint: "localhost:6777",
  };

  it("gives a newly discovered host the default appearance", () => {
    const [profile] = upsertHostConnectionInProfiles({
      profiles: [],
      serverId: "srv_new",
      connection,
    });

    expect(profile.appearance).toEqual({ color: "none", badgeDisplay: "auto" });
  });

  it("keeps the appearance the user chose when the host reconnects", () => {
    const existing: HostProfile = {
      ...makeHost("srv_known"),
      appearance: { color: "amber", badgeDisplay: "hidden" },
      connections: [],
    };

    const [profile] = upsertHostConnectionInProfiles({
      profiles: [existing],
      serverId: "srv_known",
      connection,
    });

    expect(profile.appearance).toEqual({ color: "amber", badgeDisplay: "hidden" });
  });

  it("replaces a direct connection when its settings change", () => {
    const existingConnection: HostConnection = {
      id: "direct:example.test:6767",
      type: "directTcp",
      endpoint: "example.test:6767",
      useTls: false,
    };
    const existing: HostProfile = {
      ...makeHost("srv_known"),
      password: "old-secret",
      connections: [existingConnection],
      preferredConnectionId: existingConnection.id,
    };
    const replacement: HostConnection = {
      ...existingConnection,
      useTls: true,
    };

    const [profile] = upsertHostConnectionInProfiles({
      profiles: [existing],
      serverId: "srv_known",
      password: "new-secret",
      connection: replacement,
    });

    expect(profile.connections).toEqual([replacement]);
    expect(profile.password).toBe("new-secret");
    expect(profile.preferredConnectionId).toBe(replacement.id);
  });

  it("replaces old relay routes, password, and preference when the relay identity changes", () => {
    const oldRelay: HostConnection = {
      id: "relay:relay.example:443",
      type: "relay",
      relayEndpoint: "relay.example:443",
      daemonPublicKeyB64: "old-key",
    };
    const direct: HostConnection = {
      id: "direct:localhost:6777",
      type: "directTcp",
      endpoint: "localhost:6777",
      useTls: false,
    };
    const newRelay: HostConnection = {
      id: "relay:relay.example:443",
      type: "relay",
      relayEndpoint: "relay.example:443",
      daemonPublicKeyB64: "new-key",
    };
    const existing: HostProfile = {
      ...makeHost("srv_known"),
      password: "old-secret",
      connections: [oldRelay, direct],
      preferredConnectionId: oldRelay.id,
    };

    const [profile] = upsertHostConnectionInProfiles({
      profiles: [existing],
      serverId: "srv_known",
      connection: newRelay,
    });

    expect(profile.connections).toEqual([newRelay, direct]);
    expect(profile.password).toBeUndefined();
    expect(profile.preferredConnectionId).toBe(newRelay.id);
  });

  it("updates one relay route instead of duplicating the same normalized endpoint", () => {
    const saved: HostConnection = {
      id: "relay:relay.example:443",
      type: "relay",
      relayEndpoint: "relay.example:443",
      daemonPublicKeyB64: "same-key",
      label: "Old label",
    };
    const incoming: HostConnection = {
      id: "relay:wss:relay.example:443",
      type: "relay",
      relayEndpoint: "relay.example:443",
      useTls: true,
      daemonPublicKeyB64: "same-key",
      label: "Home VPS",
    };
    const existing: HostProfile = {
      ...makeHost("srv_known"),
      connections: [saved],
      preferredConnectionId: saved.id,
    };

    const [profile] = upsertHostConnectionInProfiles({
      profiles: [existing],
      serverId: "srv_known",
      connection: incoming,
    });

    expect(profile.connections).toEqual([incoming]);
    expect(profile.preferredConnectionId).toBe(incoming.id);
  });

  it("keeps relay routes that share the same daemon identity", () => {
    const firstRelay: HostConnection = {
      id: "relay:relay-a.example:443",
      type: "relay",
      relayEndpoint: "relay-a.example:443",
      daemonPublicKeyB64: "same-key",
    };
    const secondRelay: HostConnection = {
      id: "relay:relay-b.example:443",
      type: "relay",
      relayEndpoint: "relay-b.example:443",
      daemonPublicKeyB64: "same-key",
    };
    const existing: HostProfile = {
      ...makeHost("srv_known"),
      password: "secret",
      connections: [firstRelay],
      preferredConnectionId: firstRelay.id,
    };

    const [profile] = upsertHostConnectionInProfiles({
      profiles: [existing],
      serverId: "srv_known",
      connection: secondRelay,
    });

    expect(profile.connections).toEqual([firstRelay, secondRelay]);
    expect(profile.password).toBe("secret");
    expect(profile.preferredConnectionId).toBe(firstRelay.id);
  });

  it("can prefer an existing connection without reordering the saved routes", () => {
    const first: HostConnection = {
      id: "direct:a:6777",
      type: "directTcp",
      endpoint: "a:6777",
      useTls: false,
    };
    const second: HostConnection = {
      id: "direct:b:6777",
      type: "directTcp",
      endpoint: "b:6777",
      useTls: false,
    };
    const existing: HostProfile = {
      ...makeHost("srv_known"),
      connections: [first, second],
      preferredConnectionId: first.id,
    };

    const [profile] = preferConnectionInProfiles({
      profiles: [existing],
      serverId: "srv_known",
      connectionId: second.id,
      now: "2026-02-01T00:00:00.000Z",
    });

    expect(profile?.preferredConnectionId).toBe(second.id);
    expect(profile?.connections).toEqual([first, second]);
    expect(profile?.updatedAt).toBe("2026-02-01T00:00:00.000Z");
  });
});

describe("resolveActiveHostServerId", () => {
  it("uses the selected host when one is set", () => {
    expect(
      resolveActiveHostServerId({
        selectedServerId: "srv_selected",
        localServerId: "srv_local",
        hosts: [makeHost("srv_local"), makeHost("srv_selected")],
        orderedHosts: [makeHost("srv_local"), makeHost("srv_selected")],
      }),
    ).toBe("srv_selected");
  });

  it("falls back to the local host when it is connected", () => {
    expect(
      resolveActiveHostServerId({
        selectedServerId: null,
        localServerId: "srv_local",
        hosts: [makeHost("srv_local"), makeHost("srv_remote")],
        orderedHosts: [makeHost("srv_local"), makeHost("srv_remote")],
      }),
    ).toBe("srv_local");
  });

  it("skips a stopped local daemon and uses the first connected host", () => {
    // Regression: a stopped local daemon's serverId persists but isn't in `hosts`.
    // Falling back to it would resolve the section to an unknown id ("host not found").
    expect(
      resolveActiveHostServerId({
        selectedServerId: null,
        localServerId: "srv_local_stopped",
        hosts: [makeHost("srv_remote")],
        orderedHosts: [makeHost("srv_remote")],
      }),
    ).toBe("srv_remote");
  });

  it("returns null when no hosts are connected", () => {
    expect(
      resolveActiveHostServerId({
        selectedServerId: null,
        localServerId: "srv_local_stopped",
        hosts: [],
        orderedHosts: [],
      }),
    ).toBeNull();
  });

  it("ignores a selected host that is not connected", () => {
    // A stale selection (e.g. the host was removed) must not be used unless it is
    // currently connected, or the section resolves to an unknown id ("host not found").
    expect(
      resolveActiveHostServerId({
        selectedServerId: "srv_stale_selection",
        localServerId: null,
        hosts: [makeHost("srv_remote")],
        orderedHosts: [makeHost("srv_remote")],
      }),
    ).toBe("srv_remote");
  });

  it("falls through a disconnected selection to the connected local host", () => {
    expect(
      resolveActiveHostServerId({
        selectedServerId: "srv_stale_selection",
        localServerId: "srv_local",
        hosts: [makeHost("srv_local"), makeHost("srv_remote")],
        orderedHosts: [makeHost("srv_local"), makeHost("srv_remote")],
      }),
    ).toBe("srv_local");
  });
});
