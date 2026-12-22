import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { ToastProvider } from "@/contexts/toast-context";
import { useDownloadStore, type Download } from "@/stores/download-store";
import { DownloadToast } from "./download-toast";

it("keeps download progress visible and starts a fresh lifetime for its result", () => {
  const container = document.createElement("div");
  document.body.append(container);
  const root = createRoot(container);
  const file: Download = {
    id: "download",
    serverId: "server",
    scopeId: "scope",
    fileName: "notes.txt",
    status: "downloading",
    startedAt: Date.now(),
  };
  const store = useDownloadStore;
  const notice = page.getByTestId("download-toast");
  try {
    vi.useFakeTimers();
    store.setState({ downloads: new Map([[file.id, file]]), activeDownloadId: file.id });
    flushSync(() =>
      root.render(
        <ToastProvider>
          <DownloadToast />
        </ToastProvider>,
      ),
    );
    expect(notice.element().textContent).toContain(file.fileName);
    flushSync(() =>
      store.getState().updateProgress(file.id, {
        percent: 0.5,
        speed: 512,
        bytesWritten: 512,
        totalBytes: 1024,
        eta: 1,
      }),
    );
    flushSync(() => vi.advanceTimersByTime(10000));
    expect(notice.element().textContent).toContain("50%");
    flushSync(() => store.getState().failDownload(file.id, "Download unavailable"));
    flushSync(() => vi.advanceTimersByTime(2999));
    expect(notice.element().textContent).toContain("Download unavailable");
    expect(store.getState().activeDownloadId).toBe(file.id);
    flushSync(() => vi.advanceTimersByTime(1));
    expect(notice.query()).toBeNull();
    expect(store.getState().activeDownloadId).toBeNull();
  } finally {
    flushSync(() => root.unmount());
    container.remove();
    store.setState(store.getInitialState());
    vi.useRealTimers();
  }
});
