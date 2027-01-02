// @vitest-environment jsdom
import React from "react";
import { act, cleanup, fireEvent, render } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import { FileDropContext } from "./context";
import { useFileDropZoneController } from "./use-file-drop-zone-controller";
import { useFileDrop } from "./use-file-drop";
import { useDropListeners } from "./use-drop-listeners";

const mocks = vi.hoisted(() => ({ prepareDrop: vi.fn(), persist: vi.fn() }));
vi.mock("@/desktop/host", () => ({
  getDesktopHost: () => ({ webUtils: mocks }),
}));
vi.mock("@/constants/platform", () => ({ isWeb: true }));
vi.mock("@/attachments/service", () => ({
  persistAttachmentFromBlob: mocks.persist,
}));
vi.mock("./deliver-dropped-paths", () => ({}));
vi.mock("react-native-reanimated", async () => {
  const { useRef } = await import("react");
  return { useSharedValue: (value: boolean) => useRef({ value }).current };
});

afterEach(() => {
  cleanup();
  vi.resetAllMocks();
});

interface Target {
  receiverKey: string;
  report: (event: string) => void;
  disabled?: boolean;
  busy?: boolean;
}
function Receiver({ receiverKey, report, disabled, busy }: Target) {
  useFileDrop(
    {
      onGenericFiles: (items) => report("files:" + items.length),
      onFiles: (items) => report("images:" + items.length),
    },
    { receiverKey, disabled, busy },
  );
  return null;
}

function Zone(props: Target) {
  const controller = useFileDropZoneController({ disabled: false });
  const ref = useDropListeners({ ...controller, disabled: false });
  return (
    <FileDropContext.Provider value={controller.ctx}>
      <div ref={ref as React.RefObject<HTMLDivElement>}>
        <Receiver {...props} />
      </div>
    </FileDropContext.Provider>
  );
}

for (const scenario of [
  "redraw",
  "replace",
  "disable",
  "unmount",
  "replace-during-image",
  "busy-after-generic",
  "disable-image",
  "cancel-then-enable-image",
  "disable-mixed",
]) {
  test("pending local drop " + scenario, async () => {
    let finish!: () => void;
    let finishImage!: () => void;
    mocks.prepareDrop.mockReturnValue(
      new Promise<void>((done) => {
        finish = done;
      }),
    );
    mocks.persist.mockReturnValue(
      new Promise((done) => {
        finishImage = () => done({ id: "test" });
      }),
    );
    const first = vi.fn();
    const next = vi.fn();
    const view = render(<Zone receiverKey="a" report={first} />);
    await act(async () => {});
    const files = [
      new File(["sample"], "sample.txt", { type: "text/plain" }),
      new File(["synthetic"], "sample.png", { type: "image/png" }),
    ];
    const imageOnly = scenario === "disable-image" || scenario === "cancel-then-enable-image";
    if (imageOnly) files.shift();
    fireEvent.drop(view.container.firstChild!, {
      dataTransfer: { files, types: ["Files"] },
    });
    expect(mocks.prepareDrop).toHaveBeenCalledOnce();
    const later =
      scenario === "replace-during-image" ||
      scenario === "busy-after-generic" ||
      imageOnly ||
      scenario === "disable-mixed";
    if (scenario === "unmount") view.unmount();
    else if (!later)
      view.rerender(
        <Zone
          receiverKey={scenario === "replace" ? "b" : "a"}
          report={next}
          disabled={scenario === "disable"}
        />,
      );
    await act(async () => {
      finish();
    });
    if (later)
      view.rerender(
        <Zone
          receiverKey={scenario === "replace-during-image" ? "b" : "a"}
          report={next}
          disabled={imageOnly || scenario === "disable-mixed"}
          busy={scenario === "busy-after-generic"}
        />,
      );
    if (scenario === "cancel-then-enable-image")
      view.rerender(<Zone receiverKey="a" report={next} />);
    await act(async () => {
      finishImage();
    });
    const firstFiles = imageOnly ? "files:1" : "files:2";
    expect(first.mock.calls.flat()).toEqual(later ? [firstFiles] : []);
    const fallback = scenario === "busy-after-generic" ? ["images:1"] : [];
    expect(next.mock.calls.flat()).toEqual(
      scenario === "redraw" ? ["files:2", "images:1"] : fallback,
    );
    expect(mocks.persist).toHaveBeenCalledTimes(later || scenario === "redraw" ? 1 : 0);
  });
}
