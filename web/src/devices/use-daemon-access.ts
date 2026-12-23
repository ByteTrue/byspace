import { useCallback, useEffect, useRef, useState } from "react";
import type {
  AccessAccountEntry,
  AccessPolicyResult,
  AccessStatusPayload,
  DaemonConnection,
} from "@/daemon/daemon-connection";
import type { AccessInvitationSummary } from "@/protocol/messages";
import { getErrorMessage } from "@/protocol/error-utils";
import { getAppDeviceKeyStore } from "./device-key-store";
import type { DeviceKeyState } from "./access-model";

export type AccessLoadState =
  | { status: "loading" }
  | {
      status: "ready";
      policy: AccessStatusPayload["policy"];
      currentAccount: AccessStatusPayload["currentAccount"];
      accounts: readonly AccessAccountEntry[];
      invitations?: readonly AccessInvitationSummary[];
      directoryReceivedAtMs: number;
    }
  | { status: "error"; message: string };

export interface DaemonAccess {
  state: AccessLoadState;
  deviceKey: DeviceKeyState;
  setPolicy(input: {
    mode?: "open" | "protected";
    relayRequiresAuth?: boolean;
  }): Promise<AccessPolicyResult>;
  revokeCredential(credentialId: string): Promise<void>;
  revokeAccount(accountId: string): Promise<void>;
  revokeInvitation(invitationId: string): Promise<void>;
  reload(): void;
}

interface DirectorySnapshot {
  accounts: readonly AccessAccountEntry[];
  invitations?: readonly AccessInvitationSummary[];
}

interface Directory {
  epoch?: number;
  snapshot: DirectorySnapshot | null;
  receivedAtMs: number;
  error: string | null;
}

export interface AccessSources {
  epoch?: number;
  statusData: AccessStatusPayload | undefined;
  statusError: unknown;
  directory: Directory | null;
}

/** Joins the host's two answers. Each keeps its own error so one never hides the other. */
export function resolveAccessState(sources: AccessSources): AccessLoadState {
  const { epoch, statusData, statusError } = sources;
  const directory =
    sources.directory &&
    (epoch === undefined ||
      sources.directory.epoch === undefined ||
      sources.directory.epoch === epoch)
      ? sources.directory
      : null;
  const error =
    statusData === undefined && statusError
      ? getErrorMessage(statusError)
      : (directory?.error ?? null);
  if (error) return { status: "error", message: error };
  if (!statusData || !directory?.snapshot) return { status: "loading" };
  return {
    status: "ready",
    policy: statusData.policy,
    currentAccount: statusData.currentAccount,
    accounts: directory.snapshot.accounts,
    ...(directory.snapshot.invitations !== undefined
      ? { invitations: directory.snapshot.invitations }
      : {}),
    directoryReceivedAtMs: directory.receivedAtMs,
  };
}

function directoryOfList(
  payload:
    | {
        accounts: readonly AccessAccountEntry[];
        invitations?: readonly AccessInvitationSummary[];
      }
    | undefined,
): Directory["snapshot"] | null {
  if (!payload || !Array.isArray(payload.accounts)) return null;
  return {
    accounts: payload.accounts,
    ...(payload.invitations !== undefined ? { invitations: payload.invitations } : {}),
  };
}

function directoryOfChanged(
  payload:
    | {
        accounts: readonly AccessAccountEntry[];
        invitations?: readonly AccessInvitationSummary[];
      }
    | undefined,
): Directory["snapshot"] | null {
  return directoryOfList(payload);
}

function withoutCredential(
  accounts: readonly AccessAccountEntry[],
  credentialId: string,
): readonly AccessAccountEntry[] {
  return accounts.map((account) => {
    if (!account.credentials) return account;
    return {
      ...account,
      credentials: account.credentials.filter((credential) => credential.id !== credentialId),
    };
  });
}

export function useDaemonAccess(
  connection: DaemonConnection | null,
  enabled: boolean,
): DaemonAccess {
  const [state, setState] = useState<AccessLoadState>({ status: "loading" });
  const [deviceKey, setDeviceKey] = useState<DeviceKeyState>({ status: "loading" });
  const [reloadTick, setReloadTick] = useState(0);
  const stateRef = useRef(state);
  stateRef.current = state;

  useEffect(() => {
    let active = true;
    void getAppDeviceKeyStore()
      .peekPublicKeyB64()
      .catch(() => null)
      .then((publicKeyB64) => {
        if (active) setDeviceKey({ status: "ready", publicKeyB64 });
        return undefined;
      });
    return () => {
      active = false;
    };
  }, []);

  useEffect(() => {
    if (!enabled || !connection) {
      setState({ status: "loading" });
      return undefined;
    }
    let active = true;
    let subscriptionId: string | null = null;
    let statusData: AccessStatusPayload | undefined;
    let statusError: unknown = null;
    let directory: Directory | null = null;
    const publish = () => {
      if (!active) return;
      setState(resolveAccessState({ statusData, statusError, directory }));
    };
    const loadStatus = async () => {
      try {
        const next = await connection.getAccessStatus();
        if (!active || !next) return;
        statusData = next;
        statusError = null;
        publish();
      } catch (error: unknown) {
        if (!active) return;
        statusError = error;
        publish();
      }
    };
    const loadDirectory = async () => {
      try {
        const next = await connection.listAccessAccounts({ observe: true });
        if (!active || !next) return;
        subscriptionId = next.subscriptionId ?? null;
        const snapshot = directoryOfList(next);
        directory = {
          snapshot: snapshot ?? { accounts: [] },
          receivedAtMs: Date.now(),
          error: null,
        };
        publish();
      } catch (error: unknown) {
        if (!active) return;
        directory = {
          snapshot: directory?.snapshot ?? { accounts: [] },
          receivedAtMs: directory?.receivedAtMs ?? 0,
          error: getErrorMessage(error),
        };
        publish();
      }
    };
    const unsubscribe =
      typeof connection.on === "function"
        ? connection.on("access.accounts.changed", (message) => {
            if (!active) return;
            if (subscriptionId !== null && message.payload.subscriptionId !== subscriptionId) {
              return;
            }
            const snapshot = directoryOfChanged(message.payload);
            if (!snapshot) return;
            directory = {
              snapshot,
              receivedAtMs: Date.now(),
              error: null,
            };
            publish();
          })
        : () => undefined;
    void loadStatus();
    void loadDirectory();
    return () => {
      active = false;
      if (typeof unsubscribe === "function") unsubscribe();
      if (typeof connection.listAccessAccounts === "function") {
        const release = connection.listAccessAccounts({ observe: false });
        if (release && typeof release.catch === "function") {
          void release.catch(() => undefined);
        }
      }
    };
  }, [connection, enabled, reloadTick]);

  const requireConnection = useCallback(() => {
    if (!connection) throw new Error("Host is disconnected");
    return connection;
  }, [connection]);

  const reload = useCallback(() => {
    setReloadTick((tick) => tick + 1);
  }, []);

  const setPolicy = useCallback<DaemonAccess["setPolicy"]>(
    async (input) => {
      const result = await requireConnection().setAccessPolicy(input);
      setState((previous) =>
        previous.status === "ready" ? { ...previous, policy: result.policy } : previous,
      );
      return result;
    },
    [requireConnection],
  );

  const revokeCredential = useCallback<DaemonAccess["revokeCredential"]>(
    async (credentialId) => {
      const result = await requireConnection().revokeAccessCredential(credentialId);
      if (result && result.revoked === false) return;
      setState((previous) =>
        previous.status === "ready"
          ? {
              ...previous,
              accounts: withoutCredential(previous.accounts, credentialId),
            }
          : previous,
      );
    },
    [requireConnection],
  );

  const revokeAccount = useCallback<DaemonAccess["revokeAccount"]>(
    async (accountId) => {
      const result = await requireConnection().revokeAccessAccount(accountId);
      if (result && result.revoked === false) return;
      setState((previous) => {
        if (previous.status !== "ready") return previous;
        return {
          ...previous,
          accounts: previous.accounts.filter((account) => account.id !== accountId),
          ...(previous.invitations
            ? {
                invitations: previous.invitations.filter(
                  (invitation) => invitation.targetAccountId !== accountId,
                ),
              }
            : {}),
        };
      });
    },
    [requireConnection],
  );

  const revokeInvitation = useCallback<DaemonAccess["revokeInvitation"]>(
    async (invitationId) => {
      const result = await requireConnection().revokeAccessInvitation(invitationId);
      if (result && result.revoked === false) return;
      setState((previous) => {
        if (previous.status !== "ready" || !previous.invitations) return previous;
        return {
          ...previous,
          invitations: previous.invitations.filter((invitation) => invitation.id !== invitationId),
        };
      });
    },
    [requireConnection],
  );

  return {
    state: stateRef.current,
    deviceKey,
    setPolicy,
    revokeCredential,
    revokeAccount,
    revokeInvitation,
    reload,
  };
}
