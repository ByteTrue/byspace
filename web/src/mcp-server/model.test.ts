import { describe, expect, it } from "vitest";
import type { DaemonPermission } from "@/protocol/daemon-permissions";
import type {
  McpServerAccess,
  McpServerApproval,
  McpServerStatus,
  SessionOutboundMessage,
} from "@/protocol/messages";
import {
  createMcpServerModel,
  McpServerUnavailableError,
  type McpServerClient,
  type McpServerConfigPatch,
  type McpServerObservation,
} from "./model";
import { fakeApproval, fakeCredential, fakeStatus } from "./test-fixtures";

type Observer<Snapshot> = Parameters<McpServerObservation<Snapshot>["subscribe"]>[0];

/** A daemon subscription the test drives by hand. */
class FakeObservation<Snapshot> implements McpServerObservation<Snapshot> {
  observer: Observer<Snapshot> | null = null;
  released = false;
  subscribe(observer: Observer<Snapshot>) {
    this.observer = observer;
    return () => {
      this.observer = null;
    };
  }
  async release() {
    this.released = true;
  }
  snapshot(value: Snapshot, subscriptionId = "sub-access") {
    this.observer?.snapshot(value, subscriptionId);
  }
  update(message: SessionOutboundMessage) {
    this.observer?.update(message);
  }
  fail(error: Error) {
    this.observer?.error?.(error);
  }
}

class FakeClient implements McpServerClient {
  status = new FakeObservation<{ status: McpServerStatus }>();
  access = new FakeObservation<McpServerAccess>();
  configs: unknown[] = [];
  decisions: unknown[] = [];
  accessRequested = false;
  account = "owner";
  constructor(public permissions?: DaemonPermission[]) {}
  getLastServerInfoMessage() {
    return { currentAccount: { id: this.account }, permissions: this.permissions };
  }
  observeMcpServerStatus() {
    return this.status;
  }
  observeMcpServerAccess() {
    this.accessRequested = true;
    return this.access;
  }
  async configureMcpServer(patch: McpServerConfigPatch) {
    this.configs.push(patch);
    const base = fakeStatus();
    return {
      ...base,
      ...(patch.enabled !== undefined ? { enabled: patch.enabled } : {}),
      ...(patch.auth ? { auth: { ...base.auth, ...patch.auth } } : {}),
    };
  }
  async listTunnelProviders() {
    return { providers: [] };
  }
  async createMcpServerToken(): Promise<never> {
    throw new Error("not used");
  }
  async revokeMcpServerCredential() {
    return true;
  }
  async decideMcpServerApproval(
    input:
      | { approvalId: string; decision: "approve"; permissions: DaemonPermission[] }
      | { approvalId: string; decision: "deny" },
  ) {
    this.decisions.push(input);
  }
  async createMcpServerApprovalCode() {
    return { code: "ABCDE-FGHJK", expiresAt: "2026-01-01T00:10:00.000Z" };
  }
}

function accessChanged(approvals: McpServerApproval[]): SessionOutboundMessage {
  return {
    type: "mcp_server.access.changed",
    payload: { subscriptionId: "sub-access", credentials: [], approvals },
  };
}

function fakeHost(initial: FakeClient | null) {
  let client = initial;
  let removed = false;
  let epoch = 1;
  const listeners = new Set<() => void>();
  return {
    getConnection: () => (removed ? null : { client, generation: 1, epoch }),
    reconnect() {
      epoch++;
      this.connect(client);
    },
    remove() {
      removed = true;
      this.connect(null);
    },
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    connect(next: FakeClient | null) {
      client = next;
      for (const listener of listeners) listener();
    },
  };
}

describe("MCP Server model", () => {
  it("keeps only enabled context on interruption and drops it when removed", async () => {
    const client = new FakeClient();
    const host = fakeHost(client);
    const model = createMcpServerModel(host);
    const stop = model.subscribe(() => {});
    client.status.snapshot({ status: fakeStatus() });
    client.access.snapshot({ credentials: [fakeCredential()], approvals: [fakeApproval()] });
    host.connect(null);
    expect(model.getSnapshot()).toEqual({ host: "offline", retained: { enabled: true } });
    await expect(model.configure({ enabled: false })).rejects.toThrow(McpServerUnavailableError);
    host.remove();
    expect(model.getSnapshot()).toEqual({ host: "offline" });
    stop();
  });

  it("ignores old updates and mutation results on the same client while a second device resolves a sign-in", async () => {
    const client = new FakeClient();
    const host = fakeHost(client);
    const model = createMcpServerModel(host);
    const stop = model.subscribe(() => {});
    client.status.snapshot({ status: fakeStatus() });
    client.access.snapshot({ credentials: [], approvals: [fakeApproval()] });
    const old = client.access.observer;
    const saving = model.configure({ enabled: false });
    const previous = client.access;
    client.access = new FakeObservation();
    client.status = new FakeObservation();
    host.reconnect();
    expect(previous.released).toBe(true);
    expect(previous.observer).toBeNull();
    old?.update(accessChanged([fakeApproval()]));
    await expect(saving).rejects.toThrow(McpServerUnavailableError);
    expect(model.getSnapshot()).toMatchObject({
      status: { kind: "loading" },
      access: { kind: "loading" },
      prompt: null,
    });
    client.status.snapshot({ status: fakeStatus() });
    client.access.snapshot({ credentials: [], approvals: [] });
    old?.snapshot({ credentials: [], approvals: [fakeApproval()] }, "sub-access");
    expect(model.getSnapshot()).toMatchObject({
      status: { value: { enabled: true } },
      access: { value: { approvals: [] } },
      prompt: null,
    });
    expect(client.configs).toEqual([{ enabled: false }]);
    stop();
  });

  it("cleans both handles on a failed subscription and retries on the same handshake", async () => {
    const client = new FakeClient();
    const failed = client.access;
    failed.subscribe = () => {
      throw new Error("setup failed");
    };
    const status = client.status;
    const host = fakeHost(client);
    const model = createMcpServerModel(host);
    const stop = model.subscribe(() => {});
    expect(status.released).toBe(true);
    expect(status.observer).toBeNull();
    expect(failed.released).toBe(true);
    expect(model.getSnapshot()).toMatchObject({ status: { kind: "error" }, prompt: null });
    await expect(model.configure({ enabled: false })).rejects.toThrow(McpServerUnavailableError);
    client.access = new FakeObservation();
    client.status = new FakeObservation();
    model.retry();
    client.access.snapshot({ credentials: [], approvals: [fakeApproval()] });
    client.status.snapshot({ status: fakeStatus() });
    expect(model.getSnapshot()).toMatchObject({
      status: { kind: "ready" },
      prompt: fakeApproval(),
    });
    stop();
    expect(client.access.released).toBe(true);
    expect(client.status.released).toBe(true);
  });

  it("drops the old account and rechecks permissions without a client change", async () => {
    const client = new FakeClient();
    const host = fakeHost(client);
    const model = createMcpServerModel(host);
    const stop = model.subscribe(() => {});
    client.status.snapshot({ status: fakeStatus() });
    client.access.snapshot({ credentials: [fakeCredential()], approvals: [fakeApproval()] });
    model.dismissPrompt("approval-1");
    client.account = "second";
    host.connect(client);
    expect(model.getSnapshot()).toMatchObject({
      status: { kind: "loading" },
      access: { kind: "loading" },
      prompt: null,
    });
    client.access.snapshot({ credentials: [], approvals: [fakeApproval()] });
    expect(model.getSnapshot()).toMatchObject({ prompt: fakeApproval() });
    client.permissions = ["daemon.read"];
    host.connect(client);
    client.status.snapshot({ status: fakeStatus() });
    expect(model.getSnapshot()).toMatchObject({
      status: { kind: "ready" },
      access: { kind: "forbidden" },
      prompt: null,
    });
    await expect(model.configure({ enabled: true })).rejects.toThrow(McpServerUnavailableError);
    await expect(model.deny("approval-1")).rejects.toThrow(McpServerUnavailableError);
    expect(client.decisions).toEqual([]);
    stop();
  });

  it("blocks access writes until the fresh snapshot and rejects a late one-time code", async () => {
    const client = new FakeClient();
    const host = fakeHost(client);
    const model = createMcpServerModel(host);
    const stop = model.subscribe(() => {});
    client.status.snapshot({ status: fakeStatus() });
    await expect(model.deny("approval-1")).rejects.toThrow(McpServerUnavailableError);
    client.access.snapshot({ credentials: [], approvals: [fakeApproval()] });
    const code = model.createApprovalCode(["daemon.read"]);
    host.reconnect();
    await expect(code).rejects.toThrow(McpServerUnavailableError);
    client.access.snapshot({ credentials: [], approvals: [] });
    await expect(model.deny("approval-1")).rejects.toThrow(McpServerUnavailableError);
    expect(client.decisions).toEqual([]);
    stop();
  });

  it("never publishes a resolved approval or revoked credential from a late access snapshot", async () => {
    const client = new FakeClient();
    const model = createMcpServerModel(fakeHost(client));
    const prompts: string[] = [];
    const stop = model.subscribe(() => {
      const state = model.getSnapshot();
      if (state.host === "online" && state.prompt) prompts.push(state.prompt.id);
    });
    client.access.update(accessChanged([fakeApproval()]));
    client.access.update(accessChanged([]));
    client.access.update({
      type: "mcp_server.access.changed",
      payload: {
        subscriptionId: "old",
        credentials: [fakeCredential()],
        approvals: [fakeApproval()],
      },
    });
    expect(model.getSnapshot()).toMatchObject({ access: { kind: "loading" }, prompt: null });
    client.access.snapshot({ credentials: [fakeCredential()], approvals: [fakeApproval()] });
    expect(prompts).toEqual([]);
    expect(model.getSnapshot()).toMatchObject({
      access: { kind: "ready", value: { credentials: [], approvals: [] } },
    });
    await expect(model.deny("approval-1")).rejects.toThrow(McpServerUnavailableError);
    await expect(model.revoke("cred-1")).rejects.toThrow(McpServerUnavailableError);
    expect(client.decisions).toEqual([]);
    client.access.update(accessChanged([fakeApproval("new")]));
    expect(model.getSnapshot()).toMatchObject({ prompt: { id: "new" } });
    stop();
  });

  it("keeps an early disabled status over a late URL and ignores retired callbacks", () => {
    const client = new FakeClient();
    const host = fakeHost(client);
    const model = createMcpServerModel(host);
    const urls: string[] = [];
    const stop = model.subscribe(() => {
      const state = model.getSnapshot();
      if (state.host === "online" && state.status.kind === "ready")
        urls.push(...state.status.value.mcpUrls);
    });
    const retired = client.status.observer;
    const changed = (subscriptionId: string, status: McpServerStatus): SessionOutboundMessage => ({
      type: "mcp_server.status.changed",
      payload: { subscriptionId, status },
    });
    host.reconnect();
    const disabled = fakeStatus({ enabled: false, mcpUrls: [] });
    client.status.update(changed("current", disabled));
    client.status.update(changed("old", fakeStatus()));
    retired?.update(changed("current", fakeStatus()));
    expect(model.getSnapshot()).toMatchObject({ status: { kind: "loading" } });
    client.status.snapshot({ status: fakeStatus() }, "current");
    retired?.snapshot({ status: fakeStatus() }, "current");
    client.status.update(changed("old", fakeStatus()));
    expect(urls).toEqual([]);
    expect(model.getSnapshot()).toMatchObject({ status: { kind: "ready", value: disabled } });
    client.status.update(changed("current", fakeStatus()));
    expect(urls).toEqual(fakeStatus().mcpUrls);
    stop();
  });

  it("withholds ambiguous access after too many early IDs and accepts a clean retry", async () => {
    const client = new FakeClient();
    const model = createMcpServerModel(fakeHost(client));
    const stop = model.subscribe(() => {});
    for (let i = 0; i < 9; i++) {
      client.access.update({
        type: "mcp_server.access.changed",
        payload: { subscriptionId: String(i), credentials: [], approvals: [] },
      });
    }
    client.access.snapshot({ credentials: [], approvals: [fakeApproval()] }, "0");
    expect(model.getSnapshot()).toMatchObject({ access: { kind: "error" }, prompt: null });
    await expect(model.deny("approval-1")).rejects.toThrow(McpServerUnavailableError);
    model.retry();
    client.access.snapshot({ credentials: [], approvals: [fakeApproval("fresh")] }, "replacement");
    expect(model.getSnapshot()).toMatchObject({ prompt: { id: "fresh" } });
    expect(client.decisions).toEqual([]);
    stop();
  });

  it("waits for the new access snapshot before accepting broadcasts on the replacement observer", () => {
    const client = new FakeClient();
    const host = fakeHost(client);
    const model = createMcpServerModel(host);
    const stop = model.subscribe(() => {});
    client.access.snapshot({ credentials: [], approvals: [fakeApproval()] }, "previous");
    host.reconnect();
    client.access.update({
      type: "mcp_server.access.changed",
      payload: { subscriptionId: "previous", credentials: [], approvals: [fakeApproval()] },
    });
    expect(model.getSnapshot()).toMatchObject({ access: { kind: "loading" }, prompt: null });
    client.access.snapshot({ credentials: [], approvals: [] });
    expect(model.getSnapshot()).toMatchObject({ access: { kind: "ready" }, prompt: null });
    client.access.update(accessChanged([fakeApproval("fresh")]));
    expect(model.getSnapshot()).toMatchObject({ prompt: { id: "fresh" } });
    stop();
  });

  it("ignores a previous subscription broadcast delivered through a fresh observer", () => {
    const client = new FakeClient();
    const host = fakeHost(client);
    const model = createMcpServerModel(host);
    const stop = model.subscribe(() => {});
    client.access.snapshot({ credentials: [], approvals: [fakeApproval()] });
    host.reconnect();
    client.access.observer?.snapshot({ credentials: [], approvals: [] }, "replacement");
    client.access.update(accessChanged([fakeApproval()]));
    expect(model.getSnapshot()).toMatchObject({
      access: { value: { approvals: [] } },
      prompt: null,
    });
    stop();
  });

  it("does not use access management to bypass network permissions or revoke a vanished credential", async () => {
    const client = new FakeClient(["access.manage", "daemon.read"]);
    const model = createMcpServerModel(fakeHost(client));
    const stop = model.subscribe(() => {});
    client.status.snapshot({ status: fakeStatus() });
    client.access.snapshot({ credentials: [], approvals: [] });
    await expect(model.configure({ enabled: true, auth: { oauth: true } })).rejects.toThrow(
      McpServerUnavailableError,
    );
    await expect(model.revoke("gone")).rejects.toThrow(McpServerUnavailableError);
    expect(client.configs).toEqual([]);
    stop();
  });

  it("reports offline until server info arrives, then opens the host online", () => {
    const host = fakeHost(null);
    const model = createMcpServerModel(host);
    const stop = model.subscribe(() => {});
    expect(model.getSnapshot()).toEqual({ host: "offline" });

    host.connect(new FakeClient());
    expect(model.getSnapshot()).toEqual({
      host: "online",
      revision: 1,
      mayConfigure: true,
      status: { kind: "loading" },
      access: { kind: "loading" },
      prompt: null,
    });
    stop();
  });

  it("never asks for access when this device cannot manage it", () => {
    const client = new FakeClient(["daemon.read"]);
    const model = createMcpServerModel(fakeHost(client));
    const stop = model.subscribe(() => {});
    client.status.snapshot({ status: fakeStatus() });
    expect(client.accessRequested).toBe(false);
    expect(client.access.observer).toBeNull();
    expect(model.getSnapshot()).toMatchObject({
      host: "online",
      status: { kind: "ready" },
      access: { kind: "forbidden" },
    });
    stop();
  });

  it("asks for access when this device may manage it", () => {
    const client = new FakeClient(["access.manage"]);
    const model = createMcpServerModel(fakeHost(client));
    const stop = model.subscribe(() => {});
    expect(client.accessRequested).toBe(true);
    expect(client.access.observer).not.toBeNull();
    expect(model.getSnapshot()).toMatchObject({ access: { kind: "loading" } });
    stop();
  });

  it("follows status and access from snapshot through changes", () => {
    const client = new FakeClient();
    const model = createMcpServerModel(fakeHost(client));
    const stop = model.subscribe(() => {});
    expect(model.getSnapshot()).toMatchObject({
      host: "online",
      revision: 1,
      mayConfigure: true,
      status: { kind: "loading" },
      access: { kind: "loading" },
    });

    client.status.snapshot({ status: fakeStatus({ enabled: false }) }, "sub-status");
    client.access.snapshot({ credentials: [], approvals: [] });
    client.status.update({
      type: "mcp_server.status.changed",
      payload: { subscriptionId: "sub-status", status: fakeStatus({ enabled: true }) },
    });
    const credential = fakeCredential();
    client.access.update({
      type: "mcp_server.access.changed",
      payload: { subscriptionId: "sub-access", credentials: [credential], approvals: [] },
    });
    expect(model.getSnapshot()).toMatchObject({
      status: { kind: "ready", value: { enabled: true } },
      access: { kind: "ready", value: { credentials: [credential], approvals: [] } },
    });
    stop();
  });

  it("prompts for each waiting sign-in until the owner decides, closes, or it expires", () => {
    const client = new FakeClient();
    const model = createMcpServerModel(fakeHost(client));
    const stop = model.subscribe(() => {});
    const first = fakeApproval("first");
    const second = fakeApproval("second");
    client.access.snapshot({ credentials: [], approvals: [first, second] });
    const prompt = () => {
      const state = model.getSnapshot();
      return state.host === "online" ? (state.prompt?.id ?? null) : "not online";
    };
    expect(prompt()).toBe("first");

    model.dismissPrompt("first");
    expect(prompt()).toBe("second");
    model.dismissPrompt("second");
    expect(prompt()).toBeNull();

    // Reopening one from settings shows that one, not the oldest.
    model.reviewApproval("second");
    expect(prompt()).toBe("second");

    client.access.update(accessChanged([first]));
    expect(prompt()).toBeNull();
    client.access.update(accessChanged([]));
    expect(prompt()).toBeNull();
    stop();
  });

  it("sends the chosen permissions with an approval", async () => {
    const client = new FakeClient();
    const model = createMcpServerModel(fakeHost(client));
    const stop = model.subscribe(() => {});
    client.access.snapshot({
      credentials: [],
      approvals: [fakeApproval("a1"), fakeApproval("a2")],
    });
    await model.approve("a1", ["daemon.read", "workspace.read"]);
    await model.deny("a2");
    expect(client.decisions).toEqual([
      { approvalId: "a1", decision: "approve", permissions: ["daemon.read", "workspace.read"] },
      { approvalId: "a2", decision: "deny" },
    ]);
    stop();
  });

  it("keeps status when this device may not manage access", () => {
    const client = new FakeClient();
    const model = createMcpServerModel(fakeHost(client));
    const stop = model.subscribe(() => {});
    client.status.snapshot({ status: fakeStatus({ enabled: true }) });
    client.access.fail(new Error("Permission denied"));
    expect(model.getSnapshot()).toMatchObject({
      status: { kind: "ready" },
      access: { kind: "error", message: "Permission denied" },
      prompt: null,
    });
    stop();
  });

  it("sends auth config patches", async () => {
    const client = new FakeClient();
    const model = createMcpServerModel(fakeHost(client));
    const stop = model.subscribe(() => {});
    client.access.snapshot({ credentials: [], approvals: [] });
    await model.configure({ auth: { bearerTokens: false, defaultPermissions: ["daemon.read"] } });
    expect(client.configs).toEqual([
      { auth: { bearerTokens: false, defaultPermissions: ["daemon.read"] } },
    ]);
    stop();
  });

  it("drops the previous host's subscriptions on reconnect and after the last listener leaves", () => {
    const before = new FakeClient();
    const host = fakeHost(before);
    const model = createMcpServerModel(host);
    const stop = model.subscribe(() => {});
    const after = new FakeClient();
    host.connect(after);
    expect(before.status.released).toBe(true);
    expect(before.access.released).toBe(true);

    before.status.snapshot({ status: fakeStatus({ enabled: true }) });
    expect(model.getSnapshot()).toMatchObject({ status: { kind: "loading" } });

    stop();
    expect(after.status.released).toBe(true);
    expect(after.access.released).toBe(true);
  });

  it("refuses commands while the host is offline", async () => {
    const model = createMcpServerModel(fakeHost(null));
    const stop = model.subscribe(() => {});
    await expect(model.configure({ enabled: true })).rejects.toThrow("The host is not connected.");
    stop();
  });
});
