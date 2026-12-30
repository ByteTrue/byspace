import { describe, expect, it } from "vitest";
import { resolveAccessState, type AccessSources } from "./use-daemon-access";

type StatusData = NonNullable<AccessSources["statusData"]>;

function status(accountId: string): StatusData {
  return {
    requestId: "request-1",
    policy: { mode: "protected", relayRequiresAuth: false, updatedAt: "2026-12-19T00:00:00Z" },
    currentAccount: {
      id: accountId,
      service: false,
      label: accountId,
      avatarRevision: null,
      permissions: [],
    },
  };
}

function directory(epoch: number, overrides: Record<string, unknown> = {}) {
  return {
    epoch,
    snapshot: { accounts: [] },
    receivedAtMs: 1_000,
    error: null,
    ...overrides,
  };
}

function sources(overrides: Partial<AccessSources>): AccessSources {
  return { epoch: 1, statusData: undefined, statusError: null, directory: null, ...overrides };
}

describe("resolveAccessState", () => {
  it("is loading until both answers arrive and ready with both", () => {
    expect(resolveAccessState(sources({ statusData: status("a") }))).toEqual({ status: "loading" });
    expect(resolveAccessState(sources({ directory: directory(1) }))).toEqual({ status: "loading" });
    expect(
      resolveAccessState(sources({ statusData: status("a"), directory: directory(1) })),
    ).toMatchObject({ status: "ready", currentAccount: { id: "a" }, directoryReceivedAtMs: 1_000 });
  });

  it("ignores a directory from an earlier connection epoch", () => {
    const afterReconnect = sources({ epoch: 2, statusData: undefined, directory: directory(1) });
    expect(resolveAccessState(afterReconnect)).toEqual({ status: "loading" });
    expect(resolveAccessState({ ...afterReconnect, statusData: status("b") })).toEqual({
      status: "loading",
    });
    const failed = directory(1, { error: "closed" });
    expect(
      resolveAccessState({ ...afterReconnect, statusData: status("b"), directory: failed }),
    ).toEqual({ status: "loading" });
  });

  it("keeps a failure from either answer and stays ready when a refetch fails with known status", () => {
    expect(
      resolveAccessState(sources({ statusError: new Error("denied"), directory: directory(1) })),
    ).toEqual({ status: "error", message: "denied" });
    expect(
      resolveAccessState(
        sources({
          statusData: status("a"),
          directory: directory(1, { snapshot: null, error: "lost" }),
        }),
      ),
    ).toEqual({ status: "error", message: "lost" });
    expect(
      resolveAccessState(
        sources({
          statusData: status("a"),
          statusError: new Error("blip"),
          directory: directory(1),
        }),
      ).status,
    ).toBe("ready");
  });
});

it("rejects an account change immediately, even before the new directory arrives", () => {
  const handshake = { accountId: "a", permissions: [] };
  const response = { ...sources({ statusData: status("b") }), handshake };
  expect(resolveAccessState(response).status).toBe("error");
  expect(resolveAccessState({ ...response, directory: directory(1) }).status).toBe("error");
});

it("withdraws management when a newer directory removes the grant or viewer", () => {
  const manager = status("a");
  manager.currentAccount.permissions.push("access.manage");
  const response = {
    ...sources({ statusData: manager }),
    handshake: { accountId: "a", permissions: ["access.manage"] as const },
  };
  const listed = (accounts: StatusData["currentAccount"][]) =>
    directory(1, { snapshot: { accounts, invitations: [] } });
  expect(
    resolveAccessState({ ...response, directory: listed([manager.currentAccount]) }).status,
  ).toBe("ready");
  expect(
    resolveAccessState({ ...response, directory: listed([status("a").currentAccount]) }).status,
  ).toBe("error");
  expect(resolveAccessState({ ...response, directory: listed([]) }).status).toBe("error");
});
