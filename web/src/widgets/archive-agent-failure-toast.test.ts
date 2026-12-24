import { describe, expect, it } from "vitest";
import { DaemonRpcError } from "@/daemon/daemon-connection";
import type { ToastShowOptions } from "@/widgets/toast-host";
import { showArchiveAgentFailureToast } from "./archive-agent-failure-toast";

function rpcError(detail: string, code?: string): DaemonRpcError {
  return new DaemonRpcError({
    requestId: "req-1",
    error: detail,
    requestType: "archive_agent_request",
    ...(code ? { code } : {}),
  });
}

describe("showArchiveAgentFailureToast", () => {
  it("shows a persistent error toast keyed to the failed agent", () => {
    const shownOptions: ToastShowOptions[] = [];
    const onRetry = () => undefined;

    showArchiveAgentFailureToast({
      toast: {
        show(_content, options = {}) {
          shownOptions.push(options);
        },
      },
      target: { serverId: "server-a", agentId: "agent-1" },
      error: rpcError("unrelated daemon detail", "agent_archive_storage"),
      onRetry,
    });

    expect(shownOptions).toEqual([
      {
        id: "archive-agent-failure:server-a:agent-1",
        variant: "error",
        durationMs: null,
        testID: "archive-agent-failure-toast",
      },
    ]);
  });
});
