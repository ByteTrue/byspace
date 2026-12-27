import "../../index.css";
import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";
import { expect, it } from "vitest";
import { page } from "vitest/browser";
import { ToastProvider, useToast } from "@/contexts/toast-context";
import { i18n } from "@/i18n/i18next";
import { DaemonRpcError } from "@/rpc/error";
import { showBulkCloseFailureToast } from "./workspace-bulk-close-failure-toast";

it("keeps a bulk RPC rejection actionable without displaying its raw detail", async () => {
  await i18n.changeLanguage("en");
  const error = new DaemonRpcError({
    requestId: "close-request",
    requestType: "agent.close_items.request",
    code: "resource_limit",
    error: "Too many in-flight requests on this connection",
  });
  let retries = 0;
  function Action() {
    const toast = useToast();
    function showFailure() {
      showBulkCloseFailureToast({
        toast,
        target: { serverId: "server-a", workspaceId: "workspace-1" },
        failureCount: 1,
        failure: { kind: "rejected", error },
        isRetrying: false,
        onRetry: async () => {
          retries++;
        },
        onDismiss() {},
      });
    }
    return (
      <button type="button" onClick={showFailure}>
        Show rejection
      </button>
    );
  }

  const container = document.createElement("div");
  document.body.append(container);
  const root = createRoot(container);
  try {
    flushSync(() =>
      root.render(
        <ToastProvider>
          <Action />
        </ToastProvider>,
      ),
    );
    await page.getByRole("button", { name: "Show rejection" }).click();
    const notice = page.getByTestId("workspace-bulk-close-failure-toast");
    await expect.element(notice).toHaveTextContent("Couldn't close 1 agent tab");
    await expect
      .element(notice)
      .toHaveTextContent("Something went wrong while archiving on the host.");
    await expect.element(notice).not.toHaveTextContent(error.detail);
    await expect.element(notice).not.toHaveTextContent(error.requestId);
    await page.getByRole("button", { name: "Retry", exact: true }).click();
    expect(retries).toBe(1);
  } finally {
    flushSync(() => root.unmount());
    container.remove();
  }
});
