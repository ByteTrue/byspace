import "../index.css";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it } from "vitest";
import { page } from "vitest/browser";
import { ConfirmDialogHost } from "@/app/confirm-dialog-host";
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
          <ConfirmDialogHost />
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
    unsubscribeConfirmListener?.();
    throw new Error("confirmation dialog failed");
  });

  await page.getByRole("button", { name: "Archive child", exact: true }).click();

  const notice = page.getByTestId("app-toast-message");
  await expect.element(notice).toHaveTextContent("An unexpected error occurred.");
  await expect.element(notice).toBeVisible();
  await expect.element(page.getByTestId("confirm-dialog")).not.toBeInTheDocument();
  await page.getByRole("button", { name: "Archive child", exact: true }).click();
  await expect.element(page.getByTestId("confirm-dialog")).toBeVisible();
  await page.getByTestId("confirm-dialog-cancel").click();
  await expect.element(page.getByTestId("confirm-dialog")).not.toBeInTheDocument();
});

it("shows one retryable archive error when confirmation succeeds but the host is offline", async () => {
  await page.getByRole("button", { name: "Archive child", exact: true }).click();
  await page.getByTestId("confirm-dialog-confirm").click();
  const notice = page.getByTestId("archive-agent-failure-toast");
  await expect.element(notice).toHaveTextContent("The host connection is unavailable.");
  await expect.element(page.getByRole("button", { name: "Retry", exact: true })).toBeVisible();
  await expect.element(page.getByTestId("app-toast-message")).not.toBeInTheDocument();
});

it("does not report an error when the user cancels confirmation", async () => {
  await page.getByRole("button", { name: "Archive child", exact: true }).click();

  const dialog = page.getByTestId("confirm-dialog");
  await expect.element(dialog).toHaveTextContent("Archive subagent?");
  await page.getByTestId("confirm-dialog-cancel").click();
  await expect.element(dialog).not.toBeInTheDocument();
  await expect.element(page.getByTestId("archive-agent-failure-toast")).not.toBeInTheDocument();
  await expect.element(page.getByTestId("app-toast-message")).not.toBeInTheDocument();
});
