import { describe, expect, it } from "vitest";
import {
  bulkCloseArchiveFailureToastId,
  showBulkCloseFailureToast,
} from "@/screens/workspace/workspace-bulk-close-failure-toast";
import type { ToastShowOptions } from "@/widgets/toast-host";

describe("bulk close failure toast", () => {
  it("shows a persistent error toast keyed to the workspace", () => {
    const shownOptions: ToastShowOptions[] = [];
    const target = { serverId: "server-a", workspaceId: "workspace-1" };

    showBulkCloseFailureToast({
      toast: {
        show(_content, options = {}) {
          shownOptions.push(options);
        },
      },
      target,
      failureCount: 2,
      failure: { kind: "omitted" },
      onRetry: () => undefined,
    });

    expect(bulkCloseArchiveFailureToastId(target)).toBe(
      "workspace-bulk-close-failure:server-a:workspace-1",
    );
    expect(shownOptions).toEqual([
      {
        id: "workspace-bulk-close-failure:server-a:workspace-1",
        variant: "error",
        durationMs: null,
        testID: "workspace-bulk-close-failure-toast",
      },
    ]);
  });
});
