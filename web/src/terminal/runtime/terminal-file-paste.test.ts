import { describe, expect, it, vi } from "vitest";
import { MAX_TERMINAL_PASTE_FILE_BYTES, pasteTerminalFiles } from "./terminal-file-paste";

function createGesture() {
  const controller = new AbortController();
  const send = vi.fn(() => true);
  const progress = vi.fn<Parameters<typeof pasteTerminalFiles>[0]["progress"]>();
  const fail = vi.fn();
  const complete = vi.fn();
  const attempt = {
    serverId: "test-host",
    workspaceId: "test-workspace",
    terminalId: "test-terminal",
    signal: controller.signal,
    isCurrent: () => !controller.signal.aborted,
    send,
  };
  const files = [new File(["readme"], "README ' 雪.txt"), new File(["image"], "image.png")];
  return {
    controller,
    send,
    progress,
    fail,
    complete,
    files,
    start: (upload: Parameters<typeof pasteTerminalFiles>[0]["upload"], bracketed = true) =>
      pasteTerminalFiles({
        files,
        attempt,
        upload,
        progress,
        fail,
        complete,
        isBracketedPaste: () => bracketed,
      }),
  };
}

describe("Terminal file paste transactions", () => {
  it("does not insert a partial list after a later upload fails, and accepts a later gesture", async () => {
    const gesture = createGesture();
    const upload = vi
      .fn()
      .mockResolvedValueOnce("/host/uploads/README ' 雪.txt")
      .mockRejectedValueOnce(new Error("refused"));
    await gesture.start(upload);

    expect(gesture.send).not.toHaveBeenCalled();
    expect(gesture.fail).toHaveBeenCalledExactlyOnceWith("file-paste-failed");

    await gesture.start(async (file) => `/host/uploads/${file.fileName}`, false);
    expect(gesture.send).toHaveBeenCalledExactlyOnceWith(
      "'/host/uploads/README '\\'' 雪.txt' '/host/uploads/image.png'",
    );
    expect(gesture.complete).toHaveBeenCalledOnce();
  });

  it.each(["cancel", "stale"] as const)("drops a delayed upload after %s", async (reason) => {
    const gesture = createGesture();
    const pending = Promise.withResolvers<string>();
    const upload = vi.fn(() => pending.promise);
    const operation = gesture.start(upload);
    await vi.waitFor(() => expect(upload).toHaveBeenCalledTimes(1));

    if (reason === "cancel") gesture.progress.mock.calls[0]![0]?.cancel();
    else gesture.controller.abort();

    pending.resolve("/host/uploads/README ' 雪.txt");
    await operation;
    expect(gesture.send).not.toHaveBeenCalled();
    expect(gesture.complete).not.toHaveBeenCalled();
    expect(gesture.fail).not.toHaveBeenCalled();
    expect(upload).toHaveBeenCalledTimes(1);
  });

  it("rejects an oversized later item before admitting any upload", async () => {
    const gesture = createGesture();
    Object.defineProperty(gesture.files[1], "size", { value: MAX_TERMINAL_PASTE_FILE_BYTES + 1 });
    const upload = vi.fn(async () => "/host/uploads/file");
    await gesture.start(upload);
    expect(upload).not.toHaveBeenCalled();
    expect(gesture.send).not.toHaveBeenCalled();
    expect(gesture.fail).toHaveBeenCalledExactlyOnceWith("file-too-large");
  });
});
