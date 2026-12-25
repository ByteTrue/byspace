import "../index.css";
import { i18n } from "@/i18n/i18next";
import { ToastProvider } from "@/contexts/toast-context";
import { Button } from "@/ui/button";
import { WifiOff } from "lucide-react";
import { useLayoutEffect } from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { useToastApi, type ToastApi } from "./toast-host";

function CaptureToast({ ready }: { ready: (api: ToastApi) => void }) {
  const api = useToastApi();
  useLayoutEffect(() => ready(api), [api, ready]);
  return null;
}

let root: Root;
let container: HTMLDivElement;
let toast: ToastApi;

beforeEach(async () => {
  await i18n.changeLanguage("en");
  await page.viewport(1000, 700);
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

afterEach(() => {
  flushSync(() => root.unmount());
  container.remove();
  vi.useRealTimers();
});

function advance(ms: number) {
  flushSync(() => vi.advanceTimersByTime(ms));
}

it("replaces the visible toast instead of stacking notices", async () => {
  flushSync(() => toast.show("First notice", { durationMs: null }));
  await expect.element(page.getByText("First notice", { exact: true })).toBeVisible();
  flushSync(() => toast.show("Second notice", { durationMs: null }));
  await expect.element(page.getByText("Second notice", { exact: true })).toBeVisible();
  await expect.element(page.getByText("First notice", { exact: true })).not.toBeInTheDocument();
});

it("pauses the default 2.2-second lifetime while hovered, then resumes its remainder", async () => {
  vi.useFakeTimers();
  const reasons: string[] = [];
  flushSync(() => toast.show("Read this action", { onDismiss: (reason) => reasons.push(reason) }));
  advance(1000);
  await page.getByRole("alert").hover();
  advance(10000);
  await expect.element(page.getByText("Read this action", { exact: true })).toBeVisible();
  await page.getByRole("alert").unhover();
  advance(1199);
  await expect.element(page.getByRole("alert")).toBeVisible();
  advance(1);
  await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
  expect(reasons).toEqual(["dismissed"]);
});

it("keeps the reconnect indicator inside its persistent status notice", async () => {
  flushSync(() =>
    toast.show("Reconnecting", {
      durationMs: null,
      compact: true,
      testID: "agent-reconnecting-toast",
      icon: (
        <WifiOff data-testid="agent-reconnecting-icon" className="size-4 text-status-warning" />
      ),
    }),
  );
  const notice = page.getByTestId("agent-reconnecting-toast");
  await expect.element(notice.getByTestId("agent-reconnecting-icon")).toBeVisible();
  const bounds = page.getByRole("alert").element().getBoundingClientRect();
  expect(bounds.width).toBeLessThan(200);
  expect(bounds.height).toBeLessThanOrEqual(40);
  await expect.element(notice).toHaveTextContent("Reconnecting");
});

it("keeps persistent notices until the user closes them", async () => {
  vi.useFakeTimers();
  const reasons: string[] = [];
  flushSync(() =>
    toast.show("Ongoing work", {
      durationMs: null,
      onDismiss: (reason) => reasons.push(reason),
    }),
  );
  advance(60000);
  await expect.element(page.getByText("Ongoing work", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Close", exact: true }).click();
  await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
  advance(60000);
  expect(reasons).toEqual(["dismissed"]);
  flushSync(() => toast.show("Next notice"));
  advance(2200);
  await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
});

it("updates keyed actions in place without changing their identity or deadline", async () => {
  vi.useFakeTimers();
  const updateKey = {};
  const actions: string[] = [];
  const reasons: string[] = [];
  flushSync(() =>
    toast.show(<Button onClick={() => actions.push("old")}>Undo</Button>, {
      id: "offer",
      updateKey,
      durationMs: 6000,
      onDismiss: (reason) => reasons.push(reason),
    }),
  );
  const original = page.getByRole("alert").element();
  advance(2000);
  flushSync(() =>
    toast.show(<Button onClick={() => actions.push("current")}>Undo</Button>, {
      id: "ignored",
      updateKey,
      durationMs: 100000,
    }),
  );
  expect(page.getByRole("alert").element()).toBe(original);
  expect(reasons).toEqual([]);
  flushSync(() => toast.dismiss("ignored"));
  await page.getByRole("button", { name: "Undo", exact: true }).click();
  expect(actions).toEqual(["current"]);
  await page.getByRole("alert").unhover();
  advance(3999);
  await expect.element(page.getByRole("alert")).toBeVisible();
  advance(1);
  await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
  expect(reasons).toEqual(["dismissed"]);
});

it("waits past replacements and gives queued idle notices their own readable lifetime", async () => {
  vi.useFakeTimers();
  const events: string[] = [];
  toast.whenIdle({ callback: () => events.push("already idle") });
  flushSync(() => {
    toast.show("Busy", { durationMs: null });
    toast.whenIdle({
      callback: () => {
        events.push("warning");
        toast.show("Late warning", { durationMs: 5000 });
      },
    });
    toast.whenIdle({ callback: () => events.push("finally idle") });
    toast.show("Replacement");
  });
  expect(events).toEqual(["already idle"]);
  advance(2200);
  expect(events).toEqual(["already idle", "warning"]);
  await expect.element(page.getByText("Late warning", { exact: true })).toBeVisible();
  advance(4999);
  expect(events).toEqual(["already idle", "warning"]);
  advance(1);
  expect(events).toEqual(["already idle", "warning", "finally idle"]);
  await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
});

it("does not flush idle work over a toast shown by a dismissal callback", async () => {
  vi.useFakeTimers();
  const events: string[] = [];
  flushSync(() => {
    toast.show("First", {
      id: "first",
      onDismiss: () => {
        events.push("dismissed");
        toast.show("Callback notice");
      },
    });
    toast.whenIdle({ callback: () => events.push("idle") });
    toast.dismiss("first");
    toast.dismiss("first");
  });
  expect(events).toEqual(["dismissed"]);
  await expect.element(page.getByText("Callback notice", { exact: true })).toBeVisible();
  advance(2200);
  expect(events).toEqual(["dismissed", "idle"]);
});

it("ignores an old timeout even when replacement happens before the browser commits it", async () => {
  vi.useFakeTimers();
  flushSync(() => toast.show("Old status", { id: "status" }));
  advance(2199);
  flushSync(() => {
    toast.show("New status", { id: "status" });
    vi.advanceTimersByTime(1);
  });
  await expect.element(page.getByText("New status", { exact: true })).toBeVisible();
  advance(2200);
  await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
});

it("keeps independent hosts and their idle queues isolated", async () => {
  vi.useFakeTimers();
  let other!: ToastApi;
  flushSync(() =>
    root.render(
      <>
        <ToastProvider>
          <CaptureToast
            ready={(api) => {
              toast = api;
            }}
          />
        </ToastProvider>
        <ToastProvider>
          <CaptureToast
            ready={(api) => {
              other = api;
            }}
          />
        </ToastProvider>
      </>,
    ),
  );
  const events: string[] = [];
  flushSync(() => {
    toast.show("Primary host", { id: "same-id", durationMs: null });
    other.show("Other host", { id: "same-id" });
    toast.whenIdle({ callback: () => events.push("primary idle") });
    other.whenIdle({ callback: () => events.push("other idle") });
  });
  advance(2200);
  expect(events).toEqual(["other idle"]);
  await expect.element(page.getByText("Primary host", { exact: true })).toBeVisible();
  await expect.element(page.getByText("Other host", { exact: true })).not.toBeInTheDocument();
  flushSync(() => other.dismiss("same-id"));
  await expect.element(page.getByText("Primary host", { exact: true })).toBeVisible();
  flushSync(() => toast.dismiss("same-id"));
  expect(events).toEqual(["other idle", "primary idle"]);
});

it("preserves status ID transitions from persistent progress to a timed result", async () => {
  vi.useFakeTimers();
  flushSync(() => toast.show("Reloading", { id: "reload", durationMs: null }));
  advance(60000);
  flushSync(() => toast.show("Reloaded", { id: "reload", variant: "success" }));
  advance(2199);
  await expect.element(page.getByText("Reloaded", { exact: true })).toBeVisible();
  advance(1);
  await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
  flushSync(() => toast.copied("Path"));
  await expect.element(page.getByText("Copied Path", { exact: true })).toBeVisible();
  advance(2200);
  await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
  flushSync(() => toast.error("Failed to save"));
  advance(3199);
  await expect.element(page.getByText("Failed to save", { exact: true })).toBeVisible();
  advance(1);
  await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
});

it("keeps a long action notice readable on a compact screen with a localized close button", async () => {
  await page.viewport(375, 812);
  await i18n.changeLanguage("zh-CN");
  flushSync(() =>
    toast.show(
      <div className="flex flex-wrap items-center gap-2">
        <span className="min-w-0 flex-1 break-words">
          Could not finish work in /workspace/a-long-directory-name-that-needs-to-wrap-on-a-phone
        </span>
        <Button variant="outline" size="sm">
          Retry
        </Button>
      </div>,
      { durationMs: null, variant: "warning" },
    ),
  );
  const alert = page.getByRole("alert");
  const bounds = alert.element().getBoundingClientRect();
  expect(bounds.left).toBeGreaterThanOrEqual(16);
  expect(bounds.right).toBeLessThanOrEqual(359);
  const retry = page.getByRole("button", { name: "Retry", exact: true });
  await expect.element(retry).toBeVisible();
  const retryBounds = retry.element().getBoundingClientRect();
  expect(retryBounds.right).toBeLessThanOrEqual(bounds.right);
  await page.screenshot({ path: "../../../.dev/vitest/toast-compact.png" });
  await page.getByRole("button", { name: "关闭", exact: true }).click();
  await expect.element(alert).not.toBeInTheDocument();
});

it("settles replacement and id dismissal once with distinct reasons", async () => {
  const reasons: string[] = [];
  flushSync(() =>
    toast.show("First notice", {
      id: "first",
      onDismiss: (reason) => reasons.push(`first:${reason}`),
    }),
  );
  flushSync(() =>
    toast.show("Second notice", {
      id: "second",
      onDismiss: (reason) => reasons.push(`second:${reason}`),
    }),
  );
  expect(reasons).toEqual(["first:replaced"]);
  flushSync(() => toast.dismiss("first"));
  await expect.element(page.getByText("Second notice", { exact: true })).toBeVisible();
  flushSync(() => {
    toast.dismiss("second");
    toast.dismiss("second");
  });
  expect(reasons).toEqual(["first:replaced", "second:dismissed"]);
  await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
});
