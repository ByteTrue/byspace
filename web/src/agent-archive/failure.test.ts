import { describe, expect, it } from "vitest";
import { DaemonRpcError } from "@/daemon/daemon-connection";
import { ArchiveAgentConnectionUnavailableError, classifyArchiveAgentFailure } from "./failure";

function rpcError(detail: string, code?: string): DaemonRpcError {
  return new DaemonRpcError({
    requestId: "req-1",
    error: detail,
    requestType: "archive_agent_request",
    ...(code ? { code } : {}),
  });
}

describe("classifyArchiveAgentFailure", () => {
  it.each([
    ["agent_archive_storage", "agent not found: agent-1", "storage"],
    ["chief_main_session", "save archived agent: not a directory", "chiefSession"],
    ["agent_not_found", "Chief main session cannot be archived", "notFound"],
    ["access_denied", "save archived agent: not a directory", "permission"],
    ["permission_denied", "Chief main session cannot be archived", "permission"],
  ] as const)(
    "classifies %s by its stable code when the detail says something unrelated",
    (code, detail, expected) => {
      expect(classifyArchiveAgentFailure(rpcError(detail, code))).toBe(expected);
    },
  );

  it("classifies a local connection-unavailable error without daemon text", () => {
    expect(classifyArchiveAgentFailure(new ArchiveAgentConnectionUnavailableError())).toBe(
      "connection",
    );
  });

  it("does not fall back to matching old daemon text when the code is absent", () => {
    expect(
      classifyArchiveAgentFailure(
        rpcError(
          "save archived agent: mkdir C:\\Users\\someone\\.byspace\\agents\\repo\\agent-1.json: not a directory",
        ),
      ),
    ).toBe("unknown");
    expect(classifyArchiveAgentFailure(rpcError("Chief main session cannot be archived"))).toBe(
      "unknown",
    );
    expect(classifyArchiveAgentFailure(rpcError("agent not found: agent-1"))).toBe("unknown");
  });

  it("uses unknown for non-RPC errors even when they carry a code field", () => {
    const error = Object.assign(new Error("open C:\\secret\\agent.json failed"), {
      code: "agent_not_found",
    });
    expect(classifyArchiveAgentFailure(error)).toBe("unknown");
  });

  it("uses unknown when an Error impersonates DaemonRpcError by name and code", () => {
    const error = Object.assign(new Error("save archived agent: denied"), {
      name: "DaemonRpcError",
      code: "agent_archive_storage",
      detail: "save archived agent: denied",
      requestId: "req-1",
      requestType: "archive_agent_request",
    });
    expect(classifyArchiveAgentFailure(error)).toBe("unknown");
  });

  it("uses unknown for an unrecognized code without exposing a raw path", () => {
    expect(
      classifyArchiveAgentFailure(
        rpcError(
          "save archived agent: open C:\\Users\\someone\\.byspace\\agents\\repo\\agent-1.json: not a directory",
          "unexpected_archive_error",
        ),
      ),
    ).toBe("unknown");
    expect(
      classifyArchiveAgentFailure(
        new Error("open C:\\Users\\someone\\.byspace\\agents\\agent.json failed"),
      ),
    ).toBe("unknown");
  });
});
