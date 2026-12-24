import "../index.css";
import { useLayoutEffect } from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { ToastProvider } from "@/contexts/toast-context";
import { DaemonRpcError } from "@/daemon/daemon-connection";
import { i18n } from "@/i18n/i18next";
import { useToastApi, type ToastApi } from "@/widgets/toast-host";
import { showArchiveAgentFailureToast } from "./archive-agent-failure-toast";

function CaptureToast({ ready }: { ready: (api: ToastApi) => void }) {
  const api = useToastApi();
  useLayoutEffect(() => ready(api), [api, ready]);
  return null;
}

function rpcError(detail: string, code: string): DaemonRpcError {
  return new DaemonRpcError({
    requestId: "req-1",
    error: detail,
    requestType: "archive_agent_request",
    code,
  });
}

let root: Root;
let container: HTMLDivElement;
let toast: ToastApi;

beforeEach(async () => {
  await i18n.changeLanguage("en");
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  flushSync(() =>
    root.render(
      <ToastProvider>
        <CaptureToast
          ready={(api) => {
            toast = api;
          }}
        />
      </ToastProvider>,
    ),
  );
});

afterEach(async () => {
  flushSync(() => root.unmount());
  container.remove();
  await i18n.changeLanguage("en");
  vi.useRealTimers();
});

it("shows the stable-code reason, stays visible, and retries", async () => {
  vi.useFakeTimers();
  const retries: string[] = [];
  flushSync(() =>
    showArchiveAgentFailureToast({
      toast,
      target: { serverId: "server-a", agentId: "agent-1" },
      error: rpcError("agent not found: agent-1", "agent_archive_storage"),
      onRetry: () => retries.push("retried"),
    }),
  );

  const notice = page.getByTestId("archive-agent-failure-toast");
  await expect.element(notice).toHaveTextContent("Couldn't archive agent");
  await expect
    .element(notice)
    .toHaveTextContent(
      "The host couldn't save the archive. Check that its BySpace home is writable, then retry.",
    );
  const text = notice.element().textContent ?? "";
  expect(text).not.toContain("agent not found");
  expect(text).not.toContain("agent-1");
  flushSync(() => vi.advanceTimersByTime(60_000));
  await expect.element(notice).toBeVisible();
  await page.getByRole("button", { name: "Retry", exact: true }).click();
  expect(retries).toEqual(["retried"]);
});

it("shows safe unknown copy in English and Chinese without leaking the daemon path", async () => {
  const detail = "open C:\\Users\\someone\\.byspace\\agents\\repo\\agent-1.json: not a directory";
  flushSync(() =>
    showArchiveAgentFailureToast({
      toast,
      target: { serverId: "server-a", agentId: "agent-1" },
      error: rpcError(detail, "unexpected_archive_error"),
      onRetry: () => undefined,
    }),
  );

  const notice = page.getByTestId("archive-agent-failure-toast");
  await expect
    .element(notice)
    .toHaveTextContent(
      "Something went wrong while archiving on the host. Check the host and try again.",
    );
  expect(notice.element().textContent).not.toContain("C:\\Users\\someone");
  expect(notice.element().textContent).not.toContain("not a directory");

  await i18n.changeLanguage("zh-CN");
  await expect.element(notice).toHaveTextContent("主机在归档时出错。请检查主机后重试。");
  expect(notice.element().textContent).not.toContain("C:\\Users\\someone");
  expect(notice.element().textContent).not.toContain("not a directory");
});
