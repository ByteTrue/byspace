import "../index.css";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useMemo, type ReactNode } from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it } from "vitest";
import { page } from "vitest/browser";
import { ConfirmDialogHost } from "@/app/confirm-dialog-host";
import { ToastApiProvider, ToastProvider, useToast } from "@/contexts/toast-context";
import { useArchiveAgent } from "@/hooks/use-archive-agent";
import { i18n } from "@/i18n/i18next";
import { getPendingConfirmDialog, subscribeConfirmDialog } from "@/utils/confirm-dialog";
import type { ToastApi } from "@/widgets/toast-host";
import { useArchiveSubagent } from "./use-archive-subagent";

function ArchiveAgentButton() {
  const { archiveAgent } = useArchiveAgent();
  return (
    <button
      type="button"
      onClick={() => void archiveAgent({ serverId: "server-a", agentId: "root" })}
    >
      Archive root
    </button>
  );
}

function ArchiveSubagentButton() {
  const archiveSubagent = useArchiveSubagent({ serverId: "server-a" });
  return (
    <button type="button" onClick={() => archiveSubagent("child-agent")}>
      Archive child
    </button>
  );
}

let failArchiveFailureToast = false;

function ArchiveSubagentWithFaultyFailureToast({ children }: { children: ReactNode }) {
  const toast = useToast();
  const api = useMemo<ToastApi>(
    () => ({
      ...toast,
      show(content, options) {
        if (failArchiveFailureToast && options?.testID === "archive-agent-failure-toast") {
          throw new Error("archive failure toast could not be shown");
        }
        toast.show(content, options);
      },
    }),
    [toast],
  );
  return <ToastApiProvider api={api}>{children}</ToastApiProvider>;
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
          <ArchiveSubagentWithFaultyFailureToast>
            <ArchiveAgentButton />
            <ArchiveSubagentButton />
          </ArchiveSubagentWithFaultyFailureToast>
          <ConfirmDialogHost />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
});

afterEach(async () => {
  failArchiveFailureToast = false;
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
  expect(notice.element().textContent).not.toContain("confirmation dialog failed");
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

it("keeps a single retryable archive error when retrying while the host stays offline", async () => {
  await page.getByRole("button", { name: "Archive child", exact: true }).click();
  await page.getByTestId("confirm-dialog-confirm").click();
  const notice = page.getByTestId("archive-agent-failure-toast");
  await expect.element(notice).toHaveTextContent("The host connection is unavailable.");

  await page.getByRole("button", { name: "Retry", exact: true }).click();

  await expect.element(notice).toHaveTextContent("The host connection is unavailable.");
  await expect.element(page.getByRole("button", { name: "Retry", exact: true })).toBeVisible();
  await expect.element(page.getByTestId("app-toast-message")).not.toBeInTheDocument();
});

it("shows safe fallback feedback when the archive failure toast could not be shown", async () => {
  failArchiveFailureToast = true;

  await page.getByRole("button", { name: "Archive child", exact: true }).click();
  await page.getByTestId("confirm-dialog-confirm").click();

  const notice = page.getByTestId("app-toast-message");
  await expect.element(notice).toHaveTextContent("An unexpected error occurred.");
  await expect.element(notice).toBeVisible();
  expect(notice.element().textContent).not.toContain("Archive agent connection unavailable");
  await expect.element(page.getByTestId("archive-agent-failure-toast")).not.toBeInTheDocument();
});

it("reports a broken failure toast for a direct archive without a confirmation handler", async () => {
  failArchiveFailureToast = true;
  await page.getByRole("button", { name: "Archive root", exact: true }).click();
  const notice = page.getByTestId("app-toast-message");
  await expect.element(notice).toHaveTextContent("An unexpected error occurred.");
  expect(notice.element().textContent).not.toContain("archive failure toast could not be shown");
  await expect.element(page.getByTestId("archive-agent-failure-toast")).not.toBeInTheDocument();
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
