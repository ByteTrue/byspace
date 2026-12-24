import "../index.css";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it } from "vitest";
import { page } from "vitest/browser";
import { ToastProvider } from "@/contexts/toast-context";
import { i18n } from "@/i18n/i18next";
import { getPendingConfirmDialog, subscribeConfirmDialog } from "@/utils/confirm-dialog";
import { useArchiveSubagent } from "./use-archive-subagent";

function ArchiveSubagentButton() {
  const archiveSubagent = useArchiveSubagent({ serverId: "server-a" });
  return (
    <button type="button" onClick={() => archiveSubagent("child-agent")}>
      Archive child
    </button>
  );
}

let root: Root;
let container: HTMLDivElement;
let unsubscribeConfirmListener: (() => void) | null = null;

beforeEach(async () => {
  await i18n.changeLanguage("en");
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  flushSync(() =>
    root.render(
      <QueryClientProvider client={queryClient}>
        <ToastProvider>
          <ArchiveSubagentButton />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
});

afterEach(async () => {
  unsubscribeConfirmListener?.();
  unsubscribeConfirmListener = null;
  getPendingConfirmDialog()?.settle(false);
  flushSync(() => root.unmount());
  container.remove();
  await i18n.changeLanguage("en");
});

it("surfaces a confirmation failure instead of swallowing it", async () => {
  unsubscribeConfirmListener = subscribeConfirmDialog(() => {
    throw new Error("confirmation dialog failed");
  });

  await page.getByRole("button", { name: "Archive child", exact: true }).click();

  const notice = page.getByTestId("app-toast-message");
  await expect.element(notice).toHaveTextContent("An unexpected error occurred.");
  await expect.element(notice).toBeVisible();
});

it("does not report an error when the user cancels confirmation", async () => {
  await page.getByRole("button", { name: "Archive child", exact: true }).click();

  const pending = getPendingConfirmDialog();
  expect(pending?.input.title).toBe("Archive subagent?");
  pending?.settle(false);

  await expect.element(page.getByTestId("app-toast-message")).not.toBeInTheDocument();
});
