import { isValidElement } from "react";
import { describe, expect, it } from "vitest";
import { DaemonRpcError } from "@/daemon/daemon-connection";
import type { ReactNode } from "react";
import type { ToastShowOptions } from "@/widgets/toast-host";
import {
  ArchiveAgentConnectionUnavailableError,
  classifyArchiveAgentFailure,
  showArchiveAgentFailureToast,
} from "./archive-agent-failure-toast";

function rpcError(detail: string, code?: string): DaemonRpcError {
  return new DaemonRpcError({
    requestId: "req-1",
    error: detail,
    requestType: "archive_agent_request",
    ...(code ? { code } : {}),
  });
}

describe("classifyArchiveAgentFailure", () => {
  it("maps a daemon archive write failure to the storage reason", () => {
    expect(
      classifyArchiveAgentFailure(
        rpcError(
          "save archived agent: mkdir C:\\Users\\someone\\.byspace\\agents\\repo\\agent-1.json: not a directory",
        ),
      ),
    ).toBe("storage");
  });

  it("maps Chief main session refusals to the chief session reason", () => {
    expect(classifyArchiveAgentFailure(rpcError("Chief main session cannot be archived"))).toBe(
      "chiefSession",
    );
  });

  it("maps missing agents, permission refusals, and connection failures", () => {
    expect(classifyArchiveAgentFailure(rpcError("agent not found: agent-1"))).toBe("notFound");
    expect(
      classifyArchiveAgentFailure(rpcError("Session is not authorized", "access_denied")),
    ).toBe("permission");
    expect(classifyArchiveAgentFailure(new ArchiveAgentConnectionUnavailableError())).toBe(
      "connection",
    );
  });

  it("does not expose an unknown raw error message as a reason", () => {
    expect(classifyArchiveAgentFailure(new Error("open C:\\secret\\path\\agent.json failed"))).toBe(
      "unknown",
    );
  });
});

describe("showArchiveAgentFailureToast", () => {
  it("shows a persistent error toast with retry for the failed agent", () => {
    const shown: Array<{ content: ReactNode; options: ToastShowOptions }> = [];
    const onRetry = () => undefined;

    showArchiveAgentFailureToast({
      toast: {
        show(content, options = {}) {
          shown.push({ content, options });
        },
      },
      target: { serverId: "server-a", agentId: "agent-1" },
      error: rpcError("save archived agent: not a directory"),
      onRetry,
    });

    expect(shown).toHaveLength(1);
    expect(shown[0].options).toEqual({
      id: "archive-agent-failure:server-a:agent-1",
      variant: "error",
      durationMs: null,
      testID: "archive-agent-failure-toast",
    });
    expect(isValidElement(shown[0].content)).toBe(true);
    expect(shown[0].content).toMatchObject({
      props: {
        failure: "storage",
        onRetry,
      },
    });
  });
});
