import React from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { I18nextProvider } from "react-i18next";
import { afterEach, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { i18n } from "@/i18n/i18next";
import type { AccessAccountEntry, AccessStatusPayload } from "@/daemon/daemon-connection";
import type { DaemonSessionSummary } from "@/protocol/messages";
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

vi.mock("@/runtime/host-runtime", () => ({
  useHostRuntimeConnection: () => mockConnection,
  useHostRuntimeSnapshot: () => null,
  useHostRuntimeIsConnected: () => false,
  useHostRuntimeClient: () => null,
}));
vi.mock("@/contexts/toast-context", () => ({
  useToast: () => toast,
}));

let root: Root | undefined;
afterEach(() => {
  flushSync(() => root?.unmount());
  document.body.replaceChildren();
  vi.clearAllMocks();
});

function render(element: React.ReactElement) {
  const container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  flushSync(() => root!.render(<I18nextProvider i18n={i18n}>{element}</I18nextProvider>));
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
  await vi.waitFor(() => {
    expect(mockConnection.revokeAccessInvitation).toHaveBeenCalledWith("inv_1");
  });
});
