import { describe, expect, it } from "vitest";
import type { AccessAccountEntry } from "@/daemon/daemon-connection";
import {
  ACCESS_PERMISSION_PRESETS,
  type AccessInvitationSummary,
  type DaemonSessionSummary,
} from "@/protocol/messages";
import {
  buildAccessImpact,
  buildDevicesScreenModel,
  describeInviteExpiry,
  type AccessSnapshot,
  type DevicesScreenInput,
  type DevicesScreenModel,
  type LiveClients,
} from "./access-model";

const NOW = Date.parse("2026-12-19T12:00:00Z");
const OWNER_PERMISSIONS = [...ACCESS_PERMISSION_PRESETS.owner];
const COLLABORATOR_PERMISSIONS = [...ACCESS_PERMISSION_PRESETS.collaborator];
const MINUTE = 60_000;

type Credential = NonNullable<AccessAccountEntry["credentials"]>[number];

function credential(
  id: string,
  accountId: string,
  overrides: Partial<Credential> = {},
): Credential {
  return {
    id,
    accountId,
    alg: "ed25519",
    publicKeyB64: `key-${id}`,
    label: `${id} device`,
    clientType: "browser",
    createdAt: "2026-12-01T00:00:00Z",
    lastUsedAt: "2026-12-19T11:00:00Z",
    revokedAt: null,
    ...overrides,
  };
}

function account(
  id: string,
  credentials: Credential[] = [],
  overrides: Partial<AccessAccountEntry> = {},
): AccessAccountEntry {
  return {
    id,
    service: false,
    label: id,
    avatarRevision: null,
    permissions: COLLABORATOR_PERMISSIONS,
    credentials,
    ...overrides,
  };
}

function invitation(
  id: string,
  overrides: Partial<AccessInvitationSummary> = {},
): AccessInvitationSummary {
  return {
    id,
    targetKind: "new_account",
    targetAccountId: null,
    targetLabel: null,
    targetPermissions: null,
    expiresAt: new Date(NOW + 30 * MINUTE).toISOString(),
    createdByAccountId: "owner",
    createdAt: "2026-12-19T11:30:00Z",
    ...overrides,
  };
}

function session(
  sessionId: string,
  overrides: Partial<DaemonSessionSummary> = {},
): DaemonSessionSummary {
  return {
    sessionId,
    principalId: `principal-${sessionId}`,
    isCurrentSession: false,
    name: sessionId,
    platform: null,
    clientType: "browser",
    appVersion: null,
    transport: "relay",
    permissions: [],
    connectedAt: "2026-12-19T11:00:00Z",
    socketCount: 1,
    ...overrides,
  };
}

function snapshot(overrides: Partial<AccessSnapshot> = {}): AccessSnapshot {
  return {
    policy: { mode: "protected", relayRequiresAuth: false },
    currentAccount: {
      id: "owner",
      service: false,
      label: "Mo",
      avatarRevision: null,
      permissions: OWNER_PERMISSIONS,
    },
    accounts: [account("owner", [credential("mac", "owner")], { permissions: OWNER_PERMISSIONS })],
    invitations: [],
    ...overrides,
  };
}

function build(overrides: Partial<DevicesScreenInput> = {}): DevicesScreenModel {
  const model = buildDevicesScreenModel({
    daemonAccounts: true,
    serverPermissions: OWNER_PERMISSIONS,
    access: snapshot(),
    clients: { status: "ready", sessions: [] },
    deviceKey: { status: "ready", publicKeyB64: "key-mac" },
    nowMs: NOW,
    ...overrides,
  });
  if (model === null) throw new Error("expected a model");
  return model;
}

function protectedModel(overrides: Partial<DevicesScreenInput> = {}) {
  const model = build(overrides);
  if (model.mode !== "owner_protected") throw new Error(`got ${model.mode}`);
  return model;
}

function openModel(overrides: Partial<DevicesScreenInput> = {}) {
  const model = build(overrides);
  if (model.mode !== "owner_open") throw new Error(`got ${model.mode}`);
  return model;
}

const ready = (...sessions: DaemonSessionSummary[]): LiveClients => ({ status: "ready", sessions });

describe("screen mode", () => {
  it("is legacy without accounts and null while an accounts host has not answered", () => {
    expect(build({ daemonAccounts: false, access: null })).toEqual({ mode: "legacy" });
    expect(
      buildDevicesScreenModel({
        daemonAccounts: true,
        serverPermissions: OWNER_PERMISSIONS,
        access: null,
        clients: { status: "loading" },
        deviceKey: { status: "loading" },
        nowMs: NOW,
      }),
    ).toBeNull();
  });

  it("shows a caller without access.manage only their own account", () => {
    const model = build({
      serverPermissions: COLLABORATOR_PERMISSIONS,
      access: snapshot({
        currentAccount: {
          id: "alex",
          service: false,
          label: "Alex",
          avatarRevision: null,
          permissions: COLLABORATOR_PERMISSIONS,
        },
        accounts: [
          account("alex", [credential("mac", "alex")]),
          account("jordan", [credential("phone", "jordan")]),
        ],
      }),
      clients: { status: "unavailable", reason: "forbidden" },
    });
    expect(model).toEqual({
      mode: "collaborator",
      yourAccount: expect.objectContaining({
        id: "alex",
        devices: [expect.objectContaining({ credentialId: "mac" })],
      }),
    });
  });

  it("keeps shared accounts, pending invites, and open mode relay rules", () => {
    const model = openModel({
      access: snapshot({
        policy: { mode: "open", relayRequiresAuth: false },
        accounts: [
          account("owner", [], { permissions: OWNER_PERMISSIONS }),
          account("sam", [credential("sam-phone", "sam")]),
        ],
        invitations: [invitation("inv-1")],
      }),
    });
    expect(model.yourAccount).toBeNull();
    expect(model.sharedAccounts.map((entry) => entry.id)).toEqual(["sam"]);
    expect(model.pendingInvitations.map((entry) => entry.id)).toEqual(["inv-1"]);
    expect(model.relayUpgradeImpact).not.toBeNull();
  });

  it("keeps your account in open mode while it has devices or relay requires auth", () => {
    const withDevice = openModel({
      access: snapshot({
        policy: { mode: "open", relayRequiresAuth: false },
        accounts: [
          account("owner", [credential("mac", "owner")], { permissions: OWNER_PERMISSIONS }),
        ],
      }),
    });
    expect(withDevice.yourAccount?.id).toBe("owner");
    const relayed = openModel({
      access: snapshot({
        policy: { mode: "open", relayRequiresAuth: true },
        accounts: [account("owner", [], { permissions: OWNER_PERMISSIONS })],
      }),
    });
    expect(relayed.yourAccount?.id).toBe("owner");
    expect(relayed.relayUpgradeImpact).toBeNull();
  });
});

describe("account rules", () => {
  it("merges the live directory label and avatar into your account", () => {
    const model = protectedModel({
      access: snapshot({
        accounts: [
          account("owner", [], {
            label: "Moe",
            avatarRevision: "custom:2",
            permissions: OWNER_PERMISSIONS,
          }),
          account("sam", [], { avatarRevision: "custom:sam" }),
        ],
      }),
    });
    expect(model.yourAccount).toMatchObject({ label: "Moe", avatarRevision: "custom:2" });
    expect(model.sharedAccounts[0].avatarRevision).toBe("custom:sam");
  });

  it("hides service accounts but keeps their sessions as other connections", () => {
    const model = protectedModel({
      access: snapshot({
        accounts: [
          account("owner", [credential("mac", "owner")], { permissions: OWNER_PERMISSIONS }),
          account("ci", [credential("ci-runner", "ci")], { service: true }),
        ],
      }),
      clients: ready(
        session("this", { credentialId: "mac" }),
        session("ci", { credentialId: "ci-runner" }),
      ),
    });
    expect(model.sharedAccounts).toEqual([]);
    expect(model.otherConnections.map((entry) => entry.sessionId)).toEqual(["ci"]);
  });

  it("restricts built-in owner changes to the built-in owner", () => {
    const sam = account("sam", [credential("sam-phone", "sam")]);
    const asOwner = protectedModel({
      access: snapshot({
        accounts: [account("owner", [], { permissions: OWNER_PERMISSIONS }), sam],
      }),
    });
    expect(asOwner.sharedAccounts[0]).toMatchObject({
      canAddDevice: true,
      canRevokeAccount: true,
      devices: [{ canRevoke: true }],
    });
    expect(asOwner.yourAccount).toMatchObject({ canAddDevice: false, canRevokeAccount: false });

    const asOtherOwner = protectedModel({
      access: snapshot({
        currentAccount: {
          id: "sam",
          service: false,
          label: "Sam",
          avatarRevision: null,
          permissions: OWNER_PERMISSIONS,
        },
        accounts: [
          account("owner", [credential("laptop", "owner", { publicKeyB64: "key-laptop" })], {
            permissions: OWNER_PERMISSIONS,
          }),
          account("sam", [], { permissions: OWNER_PERMISSIONS }),
        ],
        invitations: [
          invitation("to-owner", { targetKind: "existing_account", targetAccountId: "owner" }),
        ],
      }),
    });
    expect(asOtherOwner.sharedAccounts[0]).toMatchObject({
      id: "owner",
      canAddDevice: false,
      canRevokeAccount: false,
      devices: [{ isThisDevice: false, canRevoke: false }],
    });
    expect(asOtherOwner.pendingInvitations[0].canRevoke).toBe(false);
  });

  it("offers Add device only for accounts whose permissions the caller holds", () => {
    const model = protectedModel({
      serverPermissions: [...COLLABORATOR_PERMISSIONS, "access.manage"],
      access: snapshot({
        accounts: [
          account("owner", [], { permissions: OWNER_PERMISSIONS }),
          account("peer", [], { permissions: COLLABORATOR_PERMISSIONS }),
          account("admin", [], { permissions: OWNER_PERMISSIONS }),
        ],
      }),
    });
    const byId = Object.fromEntries(model.sharedAccounts.map((entry) => [entry.id, entry]));
    expect(byId.peer.canAddDevice).toBe(true);
    expect(byId.admin.canAddDevice).toBe(false);
  });

  it("protects the device in use by key or live current session until the key is ready", () => {
    const byKey = protectedModel({
      deviceKey: { status: "ready", publicKeyB64: "key-mac" },
    }).yourAccount.devices[0];
    expect(byKey).toMatchObject({ isThisDevice: true, canRevoke: false });

    const bySession = protectedModel({
      deviceKey: { status: "ready", publicKeyB64: null },
      clients: ready(session("s1", { credentialId: "mac", isCurrentSession: true })),
    }).yourAccount.devices[0];
    expect(bySession).toMatchObject({ isThisDevice: true, canRevoke: false });

    const loadingKey = protectedModel({
      deviceKey: { status: "loading" },
    }).yourAccount.devices[0];
    expect(loadingKey.canRevoke).toBe(false);
  });

  it("sorts devices with this device first, then online, then latest use", () => {
    const phone = credential("phone", "owner", { lastUsedAt: "2026-12-19T10:00:00Z" });
    const laptop = credential("laptop", "owner", { lastUsedAt: "2026-12-19T09:00:00Z" });
    const accounts = [
      account("owner", [laptop, phone, credential("mac", "owner")], {
        permissions: OWNER_PERMISSIONS,
      }),
    ];
    const devices = protectedModel({
      access: snapshot({ accounts }),
      clients: ready(
        session("s1", { credentialId: "phone", socketCount: 2 }),
        session("s2", { credentialId: "laptop", socketCount: 0 }),
      ),
    }).yourAccount.devices;
    expect(devices.map((device) => [device.credentialId, device.presence])).toEqual([
      ["mac", "online"],
      ["phone", "online"],
      ["laptop", "offline"],
    ]);
  });

  it.each<LiveClients>([
    { status: "unavailable", reason: "forbidden" },
    { status: "loading" },
    { status: "error", message: "lost" },
  ])("marks presence unknown while clients are unavailable", (clients) => {
    const devices = protectedModel({
      access: snapshot({
        accounts: [
          account("owner", [credential("mac", "owner"), credential("phone", "owner")], {
            permissions: OWNER_PERMISSIONS,
          }),
        ],
      }),
      clients,
    }).yourAccount.devices;
    expect(devices.find((device) => device.credentialId === "mac")?.presence).toBe("online");
    expect(devices.find((device) => device.credentialId === "phone")?.presence).toBe("unknown");
  });
});

describe("invitations and connections", () => {
  it("inherits an existing account invitation's role and hides forbidden owner invites", () => {
    const model = protectedModel({
      access: snapshot({
        accounts: [account("owner", [], { label: "Mo", permissions: OWNER_PERMISSIONS })],
        invitations: [
          invitation("mine", { targetKind: "existing_account", targetAccountId: "owner" }),
          invitation("a", { targetLabel: "Jordan", targetPermissions: COLLABORATOR_PERMISSIONS }),
          invitation("b", { targetLabel: "Riley", targetPermissions: OWNER_PERMISSIONS }),
          invitation("c"),
        ],
      }),
    });
    expect(
      model.pendingInvitations.map((entry) => [entry.id, entry.label, entry.role, entry.canRevoke]),
    ).toEqual([
      ["mine", "Mo", "owner", true],
      ["a", "Jordan", "collaborator", true],
      ["b", "Riley", "owner", true],
      ["c", null, "collaborator", true],
    ]);
  });

  it("drops expired invites and orders the soonest first", () => {
    const model = protectedModel({
      access: snapshot({
        invitations: [
          invitation("later", { expiresAt: new Date(NOW + 50 * MINUTE).toISOString() }),
          invitation("gone", { expiresAt: new Date(NOW - MINUTE).toISOString() }),
          invitation("soon", { expiresAt: new Date(NOW + 5 * MINUTE).toISOString() }),
        ],
      }),
    });
    expect(model.pendingInvitations.map((entry) => entry.id)).toEqual(["soon", "later"]);
  });

  it("lists live sessions that no enrolled device card stands for, excluding host links", () => {
    const model = protectedModel({
      clients: ready(
        session("device", { credentialId: "mac" }),
        session("password", { authMethod: "password" }),
        session("local", { credentialId: null, transport: "local_ipc" }),
        session("dropped", { authMethod: "password", socketCount: 0 }),
        session("host-link", { servesHostLink: true }),
      ),
    });
    expect(model.otherConnections.map((entry) => entry.sessionId)).toEqual([
      "password",
      "local",
      "dropped",
    ]);
  });

  it("builds impact and relay-only impact accurately", () => {
    const sessions = ready(
      session("this", { authMethod: "unprotected", transport: "relay", isCurrentSession: true }),
      session("phone", { authMethod: "unprotected", transport: "relay" }),
      session("paired", { authMethod: "device_key", transport: "relay", credentialId: "mac" }),
      session("lan", { authMethod: "unprotected", transport: "direct" }),
      session("host", { authMethod: "unprotected", transport: "relay", servesHostLink: true }),
    );
    const impact = buildAccessImpact(sessions);
    expect(impact.disconnects.map((item) => item.sessionId)).toEqual(["phone", "lan", "host"]);
    expect(impact.staysConnected.map((item) => item.sessionId)).toEqual(["this", "paired"]);

    const model = openModel({
      access: snapshot({ policy: { mode: "open", relayRequiresAuth: false } }),
      clients: sessions,
    });
    expect(model.relayUpgradeImpact?.disconnects.map((item) => item.sessionId)).toEqual([
      "phone",
      "host",
    ]);
    expect(model.relayUpgradeImpact?.staysConnected.map((item) => item.sessionId)).toEqual([
      "this",
      "paired",
    ]);
  });

  it("reports clients unavailable as error impact without promising anything", () => {
    const model = openModel({
      access: snapshot({ policy: { mode: "open", relayRequiresAuth: false } }),
      clients: { status: "unavailable", reason: "unsupported" },
    });
    expect(model.enableImpact).toEqual({
      clientsStatus: "error",
      staysConnected: [],
      disconnects: [],
    });
  });
});

describe("describeInviteExpiry", () => {
  it.each([
    [30 * MINUTE, { unit: "minutes", count: 30 }],
    [59 * MINUTE + 30_000, { unit: "hours", count: 1 }],
    [3 * 24 * 60 * MINUTE, { unit: "days", count: 3 }],
  ])("describes %i ms left", (remainingMs, expected) => {
    expect(describeInviteExpiry(remainingMs)).toEqual(expected);
  });
});
