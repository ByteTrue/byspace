import React from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { I18nextProvider } from "react-i18next";
import { afterEach, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { i18n } from "@/i18n/i18next";
import type { AccessAccountEntry, AccessStatusPayload } from "@/daemon/daemon-connection";
import type { DaemonSessionSummary } from "@/protocol/messages";
import { ConfirmDialogHost } from "@/app/confirm-dialog-host";
import { getPendingConfirmDialog } from "@/utils/confirm-dialog";
import { DevicesAccessControlSection } from "./access-control-section";
import { generateDeviceKeypair, serializeDeviceKeypairJson } from "@/daemon/device-auth";
import { DEVICE_KEYPAIR_STORAGE_KEY } from "./device-key-store";

const mockConnection = vi.hoisted(() => ({
  on: vi.fn(() => () => undefined),
  getAccessStatus: vi.fn(),
  listAccessAccounts: vi.fn(),
  listConnectedClients: vi.fn(),
  setAccessPolicy: vi.fn(),
  setDaemonPassword: vi.fn(),
  updateAccessAccount: vi.fn(),
  setAccessAccountAvatar: vi.fn(),
  getAccessAccountAvatar: vi.fn(),
  revokeAccessCredential: vi.fn(),
  revokeAccessAccount: vi.fn(),
  revokeAccessInvitation: vi.fn(),
}));

const toast = vi.hoisted(() => ({ show: vi.fn(), error: vi.fn() }));
const hostRuntime = vi.hoisted(() => ({
  hosts: [] as Array<{
    serverId: string;
    label?: string;
    connections: Array<Record<string, unknown>>;
  }>,
  setHostPassword: vi.fn().mockResolvedValue(undefined),
}));

vi.mock("@/runtime/host-runtime", () => ({
  useHostRuntimeConnection: () => mockConnection,
  useHostRuntimeSnapshot: () => ({ connectionStatus: "online", connectionEpoch: 1 }),
  useHostRuntimeIsConnected: () => true,
  useHostRuntimeClient: () => null,
  useHosts: () => hostRuntime.hosts,
  useHostMutations: () => ({ setHostPassword: hostRuntime.setHostPassword }),
  useHostRegistryLoaded: () => true,
}));
vi.mock("@/contexts/toast-context", () => ({
  useToast: () => toast,
}));

let root: Root | undefined;
afterEach(() => {
  getPendingConfirmDialog()?.settle(false);
  flushSync(() => root?.unmount());
  document.body.replaceChildren();
  hostRuntime.hosts = [];
  vi.clearAllMocks();
});

function render(element: React.ReactElement) {
  const container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  const rerender = (next: React.ReactElement) =>
    flushSync(() =>
      root!.render(
        <I18nextProvider i18n={i18n}>
          {next}
          <ConfirmDialogHost />
        </I18nextProvider>,
      ),
    );
  rerender(element);
  return rerender;
}

const ALL_PERMISSIONS: NonNullable<AccessStatusPayload["currentAccount"]["permissions"]> = [
  "daemon.read",
  "daemon.manage",
  "tunnel.manage",
  "access.manage",
  "workspace.read",
  "workspace.write",
  "workspace.manage",
  "automation.manage",
];

function ownerStatus(overrides?: Partial<AccessStatusPayload>): AccessStatusPayload {
  return {
    requestId: "status",
    policy: { mode: "open", relayRequiresAuth: false, updatedAt: "2026-01-01T00:00:00Z" },
    currentAccount: {
      id: "owner",
      service: false,
      label: "Owner",
      avatarRevision: null,
      permissions: ALL_PERMISSIONS,
    },
    ...overrides,
  };
}

function account(overrides: Partial<AccessAccountEntry>): AccessAccountEntry {
  return {
    id: "owner",
    service: false,
    label: "Owner",
    avatarRevision: null,
    permissions: ALL_PERMISSIONS,
    credentials: [
      {
        id: "cred_phone",
        accountId: "owner",
        alg: "ed25519",
        publicKeyB64: "abc",
        label: "Phone",
        clientType: "mobile",
        createdAt: "2026-01-01T00:00:00Z",
        lastUsedAt: new Date().toISOString(),
        revokedAt: null,
      },
    ],
    ...overrides,
  };
}

function session(overrides: Partial<DaemonSessionSummary>): DaemonSessionSummary {
  return {
    sessionId: "sess_other",
    principalId: "owner",
    isCurrentSession: false,
    name: null,
    platform: null,
    clientType: "browser",
    appVersion: "0.37.1",
    transport: "direct",
    authMethod: "unprotected",
    permissions: ALL_PERMISSIONS,
    connectedAt: new Date().toISOString(),
    socketCount: 1,
    ...overrides,
  };
}

const serverInfo = {
  features: { daemonAccounts: true, daemonPasswordManagement: true },
  permissions: ALL_PERMISSIONS,
  passwordConfigured: false,
  passwordManagedByEnv: false,
};

it("opens the enable impact sheet and confirms the protected policy", async () => {
  await i18n.changeLanguage("en");
  mockConnection.getAccessStatus.mockResolvedValue(ownerStatus());
  mockConnection.listAccessAccounts.mockResolvedValue({
    requestId: "list",
    subscriptionId: "sub_1",
    accounts: [account({})],
  });
  mockConnection.listConnectedClients.mockResolvedValue({
    requestId: "clients",
    sessions: [session({})],
  });
  mockConnection.setAccessPolicy.mockResolvedValue({
    requestId: "policy",
    policy: { mode: "protected", relayRequiresAuth: true, updatedAt: "2026-01-01T00:00:00Z" },
    enrolledCredentialId: null,
    disconnectedSessionCount: 1,
  });

  render(<DevicesAccessControlSection serverId="srv_1" serverInfo={serverInfo} isOnline />);

  const accessRow = page.getByTestId("devices-access-control-row");
  await expect.element(accessRow).toBeVisible();
  await expect.element(accessRow).toHaveTextContent("Enable access control");
  await expect.element(page.getByTestId("devices-account-owner")).toHaveTextContent("Owner");
  await expect.element(page.getByTestId("devices-device-cred_phone")).toHaveTextContent("Phone");

  await page.getByRole("switch", { name: "Enable access control" }).click();
  await expect.element(page.getByTestId("enable-access-control-sheet")).toBeVisible();
  await expect
    .element(page.getByTestId("enable-access-control-sheet"))
    .toHaveTextContent("Enable access control");
  await expect
    .element(page.getByTestId("enable-access-control-disconnects"))
    .toHaveTextContent("Web");

  await page.getByTestId("enable-access-control-confirm").click();
  await vi.waitFor(() => {
    expect(mockConnection.setAccessPolicy).toHaveBeenCalledWith({ mode: "protected" });
  });
});

it("shows shared accounts for an owner and hides management controls for a collaborator", async () => {
  await i18n.changeLanguage("en");
  mockConnection.getAccessStatus.mockResolvedValue({
    ...ownerStatus(),
    policy: { mode: "protected", relayRequiresAuth: true, updatedAt: "2026-01-01T00:00:00Z" },
  });
  mockConnection.listAccessAccounts.mockResolvedValue({
    requestId: "list",
    subscriptionId: "sub_1",
    accounts: [
      account({}),
      account({
        id: "acc_alice",
        label: "Alice",
        permissions: ["workspace.read", "workspace.write"],
        credentials: [
          {
            id: "cred_alice",
            accountId: "acc_alice",
            alg: "ed25519",
            publicKeyB64: "def",
            label: "Alice laptop",
            clientType: "browser",
            createdAt: "2026-01-01T00:00:00Z",
            lastUsedAt: new Date().toISOString(),
            revokedAt: null,
          },
        ],
      }),
    ],
  });

  render(<DevicesAccessControlSection serverId="srv_1" serverInfo={serverInfo} isOnline />);

  await expect.element(page.getByTestId("devices-shared-access-card")).toHaveTextContent("Alice");
  await page.getByTestId("devices-account-acc_alice").click();
  await expect
    .element(page.getByTestId("devices-revoke-account-acc_alice"))
    .toHaveTextContent("Revoke access");

  // Alice sees her own account without the access-control switch or shared list.
  flushSync(() => root!.unmount());
  document.body.replaceChildren();
  mockConnection.getAccessStatus.mockResolvedValue({
    ...ownerStatus(),
    policy: { mode: "protected", relayRequiresAuth: true, updatedAt: "2026-01-01T00:00:00Z" },
    currentAccount: {
      id: "acc_alice",
      service: false,
      label: "Alice",
      avatarRevision: null,
      permissions: ["workspace.read", "workspace.write"],
    },
  });
  mockConnection.listAccessAccounts.mockResolvedValue({
    requestId: "list",
    accounts: [
      account({
        id: "acc_alice",
        label: "Alice",
        permissions: ["workspace.read", "workspace.write"],
      }),
    ],
  });
  render(
    <DevicesAccessControlSection
      serverId="srv_1"
      serverInfo={{ ...serverInfo, permissions: ["workspace.read", "workspace.write"] }}
      isOnline
    />,
  );
  await expect.element(page.getByTestId("devices-account-acc_alice")).toHaveTextContent("Alice");
  await expect.element(page.getByTestId("devices-device-cred_phone")).toBeVisible();
  expect(document.querySelector('[data-testid="devices-access-control-row"]')).toBeNull();
  expect(document.querySelector('[data-testid="devices-shared-access-card"]')).toBeNull();
});

it("edits the profile label through the account update RPC and revokes a device", async () => {
  await i18n.changeLanguage("en");
  mockConnection.getAccessStatus.mockResolvedValue(ownerStatus());
  mockConnection.listAccessAccounts.mockResolvedValue({
    requestId: "list",
    accounts: [account({})],
  });
  mockConnection.updateAccessAccount.mockResolvedValue(account({ label: "New Name" }));
  mockConnection.revokeAccessCredential.mockResolvedValue({
    credentialId: "cred_phone",
    revoked: true,
  });

  render(<DevicesAccessControlSection serverId="srv_1" serverInfo={serverInfo} isOnline />);
  await page.getByTestId("devices-edit-profile").click();
  await expect.element(page.getByTestId("devices-profile-sheet")).toBeVisible();
  const input = document.body.querySelector<HTMLInputElement>(
    '[data-testid="devices-profile-label"]',
  );
  if (!input) throw new Error("profile label input missing");
  const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")?.set;
  setter?.call(input, "New Name");
  input.dispatchEvent(new Event("input", { bubbles: true }));
  flushSync(() => undefined);
  await page.getByTestId("devices-profile-save").click();
  await vi.waitFor(() => {
    expect(mockConnection.updateAccessAccount).toHaveBeenCalledWith({ label: "New Name" });
  });

  await page.getByTestId("devices-revoke-device-cred_phone").click();
  await expect.element(page.getByTestId("confirm-dialog")).toHaveTextContent("Revoke Phone?");
  await page.getByTestId("confirm-dialog-confirm").click();
  await vi.waitFor(() => {
    expect(mockConnection.revokeAccessCredential).toHaveBeenCalledWith("cred_phone");
  });
});

it("marks this device's credential and does not offer to revoke it", async () => {
  await i18n.changeLanguage("en");
  const keypair = generateDeviceKeypair();
  localStorage.setItem(DEVICE_KEYPAIR_STORAGE_KEY, serializeDeviceKeypairJson(keypair));
  try {
    mockConnection.getAccessStatus.mockResolvedValue(ownerStatus());
    mockConnection.listAccessAccounts.mockResolvedValue({
      requestId: "list",
      accounts: [
        account({
          credentials: [
            {
              id: "cred_this",
              accountId: "owner",
              alg: "ed25519",
              publicKeyB64: keypair.publicKeyB64,
              label: "This browser",
              clientType: "browser",
              createdAt: "2026-01-01T00:00:00Z",
              lastUsedAt: new Date().toISOString(),
              revokedAt: null,
            },
          ],
        }),
      ],
    });
    render(<DevicesAccessControlSection serverId="srv_1" serverInfo={serverInfo} isOnline />);
    const deviceRow = page.getByTestId("devices-device-cred_this");
    await expect.element(deviceRow).toHaveTextContent("This browser");
    await expect.element(deviceRow).toHaveTextContent("This device");
    expect(document.querySelector('[data-testid="devices-revoke-device-cred_this"]')).toBeNull();
  } finally {
    localStorage.removeItem(DEVICE_KEYPAIR_STORAGE_KEY);
  }
});

it("lists pending invitations on shared access and revokes them", async () => {
  await i18n.changeLanguage("en");
  const expiresAt = new Date(Date.now() + 8 * 60_000).toISOString();
  mockConnection.getAccessStatus.mockResolvedValue({
    ...ownerStatus(),
    policy: { mode: "protected", relayRequiresAuth: true, updatedAt: "2026-01-01T00:00:00Z" },
  });
  mockConnection.listAccessAccounts.mockResolvedValue({
    requestId: "list",
    accounts: [account({})],
    invitations: [
      {
        id: "inv_1",
        targetKind: "new_account",
        targetAccountId: null,
        targetLabel: "Alice",
        targetPermissions: ["workspace.read", "workspace.write"],
        expiresAt,
        createdByAccountId: "owner",
        createdAt: new Date().toISOString(),
      },
    ],
  });
  mockConnection.revokeAccessInvitation.mockResolvedValue({
    invitationId: "inv_1",
    revoked: true,
  });

  render(<DevicesAccessControlSection serverId="srv_1" serverInfo={serverInfo} isOnline />);
  const invitationRow = page.getByTestId("devices-invitation-inv_1");
  await expect.element(invitationRow).toHaveTextContent("Alice");
  await expect.element(invitationRow).toHaveTextContent("Collaborator");
  await expect.element(invitationRow).toHaveTextContent("Invite expires in 8m");
  await page.getByTestId("devices-revoke-invitation-inv_1").click();
  await expect
    .element(page.getByTestId("confirm-dialog"))
    .toHaveTextContent("Revoke invite for Alice?");
  await page.getByTestId("confirm-dialog-confirm").click();
  await vi.waitFor(() => {
    expect(mockConnection.revokeAccessInvitation).toHaveBeenCalledWith("inv_1");
  });
});

it("asks before revoking a shared account and sends nothing when cancelled", async () => {
  await i18n.changeLanguage("en");
  mockConnection.getAccessStatus.mockResolvedValue({
    ...ownerStatus(),
    policy: { mode: "protected", relayRequiresAuth: true, updatedAt: "2026-01-01T00:00:00Z" },
  });
  mockConnection.listAccessAccounts.mockResolvedValue({
    requestId: "list",
    accounts: [
      account({}),
      account({
        id: "acc_alice",
        label: "Alice",
        permissions: ["workspace.read", "workspace.write"],
        credentials: [],
      }),
    ],
  });
  render(<DevicesAccessControlSection serverId="srv_1" serverInfo={serverInfo} isOnline />);
  await page.getByTestId("devices-account-acc_alice").click();
  await page.getByTestId("devices-revoke-account-acc_alice").click();
  await expect
    .element(page.getByTestId("confirm-dialog"))
    .toHaveTextContent("Revoke access for Alice?");
  await page.getByTestId("confirm-dialog-cancel").click();
  expect(mockConnection.revokeAccessAccount).not.toHaveBeenCalled();
  await page.getByTestId("devices-revoke-account-acc_alice").click();
  await page.getByTestId("confirm-dialog-confirm").click();
  await vi.waitFor(() => {
    expect(mockConnection.revokeAccessAccount).toHaveBeenCalledWith("acc_alice");
  });
});

it("collects the current password to disable access control and forgets the local password", async () => {
  await i18n.changeLanguage("en");
  hostRuntime.hosts = [
    {
      serverId: "srv_1",
      label: "Host",
      connections: [{ id: "direct:127.0.0.1:6777", type: "directTcp", endpoint: "127.0.0.1:6777" }],
    },
  ];
  mockConnection.getAccessStatus.mockResolvedValue({
    ...ownerStatus(),
    policy: { mode: "protected", relayRequiresAuth: true, updatedAt: "2026-01-01T00:00:00Z" },
  });
  mockConnection.listAccessAccounts.mockResolvedValue({
    requestId: "list",
    accounts: [account({})],
    invitations: [],
  });
  mockConnection.listConnectedClients.mockResolvedValue({ requestId: "clients", sessions: [] });
  mockConnection.setAccessPolicy.mockResolvedValue({
    requestId: "policy",
    policy: { mode: "open", relayRequiresAuth: true, updatedAt: "2026-01-01T00:00:00Z" },
    enrolledCredentialId: null,
    disconnectedSessionCount: 0,
  });
  const devices = (passwordConfigured: boolean) => (
    <DevicesAccessControlSection
      serverId="srv_1"
      serverInfo={{
        ...serverInfo,
        currentAccount: { id: "owner" },
        permissions: [...ALL_PERMISSIONS],
        passwordConfigured,
      }}
      isOnline
    />
  );
  const rerender = render(devices(true));
  mockConnection.setDaemonPassword.mockImplementationOnce(async () => {
    // The daemon broadcasts server_info before acknowledging the password removal.
    rerender(devices(false));
    return { requestId: "pw", passwordConfigured: false, disconnectedSessionCount: 0 };
  });
  await expect.element(page.getByTestId("devices-access-control-row")).toBeVisible();
  await page.getByRole("switch", { name: "Enable access control" }).click();
  await expect.element(page.getByTestId("daemon-password-sheet")).toBeVisible();
  await expect
    .element(page.getByTestId("daemon-password-remove-warning"))
    .toHaveTextContent("the host password will be removed");
  await page.getByTestId("daemon-password-submit-button").click();
  await expect
    .element(page.getByTestId("daemon-password-current-input-field"))
    .toHaveTextContent("Enter the current password.");
  await page.getByTestId("daemon-password-current-input").fill("current-secret");
  await page.getByTestId("daemon-password-submit-button").click();
  await vi.waitFor(() => {
    expect(mockConnection.setDaemonPassword).toHaveBeenCalledWith({
      password: null,
      currentPassword: "current-secret",
    });
    expect(mockConnection.setAccessPolicy).toHaveBeenCalledWith({ mode: "open" });
    expect(hostRuntime.setHostPassword).toHaveBeenCalledWith("srv_1", null);
  });
  await vi.waitFor(() => {
    expect(document.querySelector('[data-testid="daemon-password-sheet"]')).toBeNull();
  });
});

it("shows relay latch warnings and account-aware password copy", async () => {
  await i18n.changeLanguage("en");
  mockConnection.getAccessStatus.mockResolvedValue({
    ...ownerStatus(),
    policy: { mode: "open", relayRequiresAuth: false, updatedAt: "2026-01-01T00:00:00Z" },
  });
  mockConnection.listAccessAccounts.mockResolvedValue({
    requestId: "list",
    accounts: [account({})],
  });
  mockConnection.listConnectedClients.mockResolvedValue({ requestId: "clients", sessions: [] });
  render(
    <DevicesAccessControlSection
      serverId="srv_1"
      serverInfo={{ ...serverInfo, passwordConfigured: true }}
      isOnline
    />,
  );
  const row = page.getByTestId("devices-access-control-row");
  await expect
    .element(row)
    .toHaveTextContent("Invited accounts and anyone with the password can connect");
  await page.getByRole("switch", { name: "Enable access control" }).click();
  await expect.element(page.getByTestId("relay-latch-warning")).toBeVisible();
  await expect
    .element(page.getByTestId("relay-latch-warning"))
    .toHaveTextContent("relay connections will still need an invite");
  await page.getByTestId("enable-access-control-cancel").click();

  flushSync(() => root!.unmount());
  document.body.replaceChildren();
  render(
    <DevicesAccessControlSection
      serverId="srv_1"
      serverInfo={{ ...serverInfo, passwordConfigured: false }}
      isOnline
    />,
  );
  await page.getByTestId("devices-password-row").click();
  await expect.element(page.getByTestId("daemon-password-sheet")).toBeVisible();
  await expect
    .element(page.getByTestId("daemon-password-info"))
    .toHaveTextContent("A password keeps access control on");
  await expect.element(page.getByTestId("relay-latch-warning")).toBeVisible();
});

it("shows unavailable impact copy and keeps the sheet open with the failure", async () => {
  await i18n.changeLanguage("en");
  mockConnection.getAccessStatus.mockResolvedValue(ownerStatus());
  mockConnection.listAccessAccounts.mockResolvedValue({
    requestId: "list",
    accounts: [account({})],
  });
  mockConnection.setAccessPolicy.mockRejectedValue(new Error("Only owners can do that."));
  mockConnection.listConnectedClients.mockRejectedValue(new Error("clients unavailable"));
  render(<DevicesAccessControlSection serverId="srv_1" serverInfo={serverInfo} isOnline />);
  await vi.waitFor(() => expect(mockConnection.listConnectedClients).toHaveBeenCalled());
  await page.getByRole("switch", { name: "Enable access control" }).click();
  await expect
    .element(page.getByTestId("enable-access-control-clients-pending"))
    .toHaveTextContent("Could not check who is connected");
  await page.getByTestId("enable-access-control-confirm").click();
  await expect
    .element(page.getByTestId("enable-access-control-error"))
    .toHaveTextContent("Only owners can do that.");
  await expect.element(page.getByTestId("enable-access-control-sheet")).toBeVisible();
});

it("lists other connections without repeating account devices or host links", async () => {
  await i18n.changeLanguage("en");
  mockConnection.getAccessStatus.mockResolvedValue({
    ...ownerStatus(),
    policy: { mode: "protected", relayRequiresAuth: true, updatedAt: "2026-01-01T00:00:00Z" },
  });
  mockConnection.listAccessAccounts.mockResolvedValue({
    requestId: "list",
    accounts: [account({})],
  });
  mockConnection.listConnectedClients.mockResolvedValue({
    requestId: "clients",
    sessions: [
      session({ sessionId: "sess_device", credentialId: "cred_phone", name: "Phone" }),
      session({ sessionId: "sess_password", name: "Browser", authMethod: "password" }),
      session({ sessionId: "sess_host", name: "Peer", servesHostLink: true }),
    ],
  });
  render(<DevicesAccessControlSection serverId="srv_1" serverInfo={serverInfo} isOnline />);
  const card = page.getByTestId("devices-other-connections-card");
  await expect.element(card).toBeVisible();
  await expect.element(card).toHaveTextContent("Browser");
  expect(document.querySelector('[data-testid="devices-other-connection-sess_device"]')).toBeNull();
  expect(document.querySelector('[data-testid="devices-other-connection-sess_host"]')).toBeNull();
  expect(document.querySelector('[data-testid="devices-connected-clients-card"]')).toBeNull();
});

it("protects the live current session device and rolls back a stale avatar revision", async () => {
  await i18n.changeLanguage("en");
  const keypair = generateDeviceKeypair();
  localStorage.setItem(DEVICE_KEYPAIR_STORAGE_KEY, serializeDeviceKeypairJson(keypair));
  try {
    mockConnection.getAccessStatus.mockResolvedValue(ownerStatus());
    mockConnection.listAccessAccounts.mockResolvedValue({
      requestId: "list",
      accounts: [
        account({
          avatarRevision: "custom:new",
          credentials: [
            {
              id: "cred_this",
              accountId: "owner",
              alg: "ed25519",
              publicKeyB64: keypair.publicKeyB64,
              label: "This browser",
              clientType: "browser",
              createdAt: "2026-01-01T00:00:00Z",
              lastUsedAt: new Date().toISOString(),
              revokedAt: null,
            },
          ],
        }),
      ],
    });
    mockConnection.getAccessAccountAvatar.mockResolvedValue({
      requestId: "avatar",
      accountId: "owner",
      avatarRevision: "custom:old",
      avatar: { data: "AAAA", mimeType: "image/png" },
    });
    render(<DevicesAccessControlSection serverId="srv_1" serverInfo={serverInfo} isOnline />);
    await expect
      .element(page.getByTestId("devices-device-cred_this"))
      .toHaveTextContent("This device");
    await vi.waitFor(() => {
      expect(mockConnection.getAccessAccountAvatar).toHaveBeenCalledWith("owner");
    });
    expect(document.querySelector('[data-testid="devices-account-avatar-owner"]')).toBeNull();
    expect(
      document.querySelector('[data-testid="devices-account-avatar-fallback-owner"]'),
    ).not.toBeNull();
  } finally {
    localStorage.removeItem(DEVICE_KEYPAIR_STORAGE_KEY);
  }
});

it("renders role badges, invitation role inheritance, and the add-device permission ceiling", async () => {
  await i18n.changeLanguage("en");
  const managerPermissions = [
    "daemon.read",
    "workspace.read",
    "workspace.write",
    "workspace.manage",
    "automation.manage",
    "access.manage",
  ] as const;
  mockConnection.getAccessStatus.mockResolvedValue({
    ...ownerStatus(),
    policy: { mode: "protected", relayRequiresAuth: true, updatedAt: "2026-01-01T00:00:00Z" },
  });
  mockConnection.listAccessAccounts.mockResolvedValue({
    requestId: "list",
    accounts: [
      account({}),
      account({ id: "peer", label: "Peer", permissions: ["workspace.read"], credentials: [] }),
      account({ id: "admin", label: "Admin", permissions: ALL_PERMISSIONS, credentials: [] }),
    ],
    invitations: [
      {
        id: "inv_peer",
        targetKind: "existing_account",
        targetAccountId: "peer",
        targetLabel: "Peer invite",
        targetPermissions: null,
        expiresAt: new Date(Date.now() + 10 * 60_000).toISOString(),
        createdByAccountId: "owner",
        createdAt: new Date().toISOString(),
      },
      {
        id: "inv_riley",
        targetKind: "new_account",
        targetAccountId: null,
        targetLabel: "Riley",
        targetPermissions: ALL_PERMISSIONS,
        expiresAt: new Date(Date.now() + 10 * 60_000).toISOString(),
        createdByAccountId: "owner",
        createdAt: new Date().toISOString(),
      },
    ],
  });
  render(
    <DevicesAccessControlSection
      serverId="srv_1"
      serverInfo={{
        features: { daemonAccounts: true, daemonPasswordManagement: false },
        permissions: managerPermissions,
        passwordConfigured: false,
        passwordManagedByEnv: false,
      }}
      isOnline
    />,
  );
  const peerRow = page.getByTestId("devices-account-peer");
  await expect.element(peerRow).toHaveTextContent("Collaborator");
  await peerRow.click();
  await expect.element(page.getByTestId("devices-add-device-peer")).toBeVisible();
  expect(document.querySelector('[data-testid="devices-add-device-admin"]')).toBeNull();
  const adminRow = page.getByTestId("devices-account-admin");
  await expect.element(adminRow).toHaveTextContent("Owner");
  expect(
    document.querySelector(
      '[data-testid="devices-access-card"] [data-testid="devices-password-row"]',
    ),
  ).toBeNull();

  await expect
    .element(page.getByTestId("devices-invitation-inv_peer"))
    .toHaveTextContent("Collaborator");
  await expect.element(page.getByTestId("devices-invitation-inv_riley")).toHaveTextContent("Owner");
});

it("marks the live current session device as this device and sorts online devices first", async () => {
  await i18n.changeLanguage("en");
  mockConnection.getAccessStatus.mockResolvedValue({
    ...ownerStatus(),
    policy: { mode: "protected", relayRequiresAuth: true, updatedAt: "2026-01-01T00:00:00Z" },
  });
  mockConnection.listAccessAccounts.mockResolvedValue({
    requestId: "list",
    accounts: [
      account({
        credentials: [
          {
            id: "cred_live",
            accountId: "owner",
            alg: "ed25519",
            publicKeyB64: "other-key",
            label: "Live browser",
            clientType: "browser",
            createdAt: "2026-01-01T00:00:00Z",
            lastUsedAt: "2026-01-01T00:00:00Z",
            revokedAt: null,
          },
          {
            id: "cred_phone",
            accountId: "owner",
            alg: "ed25519",
            publicKeyB64: "phone-key",
            label: "Phone",
            clientType: "mobile",
            createdAt: "2026-01-01T00:00:00Z",
            lastUsedAt: "2026-01-01T00:00:00Z",
            revokedAt: null,
          },
        ],
      }),
    ],
  });
  mockConnection.listConnectedClients.mockResolvedValue({
    requestId: "clients",
    sessions: [
      session({
        sessionId: "sess_live",
        credentialId: "cred_live",
        isCurrentSession: true,
        name: "Live browser",
      }),
      session({
        sessionId: "sess_phone",
        credentialId: "cred_phone",
        name: "Phone",
        socketCount: 2,
      }),
    ],
  });
  render(<DevicesAccessControlSection serverId="srv_1" serverInfo={serverInfo} isOnline />);
  const liveRow = page.getByTestId("devices-device-cred_live");
  await expect.element(liveRow).toHaveTextContent("This device");
  await expect.element(page.getByTestId("devices-device-cred_phone")).toHaveTextContent("Online");
  expect(document.querySelector('[data-testid="devices-revoke-device-cred_live"]')).toBeNull();
  const rows = [...document.querySelectorAll('[data-testid^="devices-device-"]')].map((node) =>
    node.getAttribute("data-testid"),
  );
  expect(rows).toEqual(["devices-device-cred_live", "devices-device-cred_phone"]);
});
