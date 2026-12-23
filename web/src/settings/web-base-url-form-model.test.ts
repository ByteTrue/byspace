import { describe, expect, test, vi } from "vitest";
import { openWebBaseUrlForm } from "./web-base-url-form-model";

describe("web base URL form model", () => {
  test("derives canonical value and disables submit for invalid URLs", () => {
    const save = vi.fn(async () => {});
    const model = openWebBaseUrlForm({ initialValue: "https://app.example/", save });
    expect(model.getState()).toMatchObject({
      normalized: "https://app.example",
      invalid: false,
      canSubmit: true,
    });

    model.setDraft("ftp://bad.example");
    expect(model.getState()).toMatchObject({ invalid: true, canSubmit: false });
    void model.save();
    expect(save).not.toHaveBeenCalled();

    model.setDraft("https://web.example.test///");
    expect(model.getState()).toMatchObject({
      normalized: "https://web.example.test",
      invalid: false,
      canSubmit: true,
    });
  });

  test("exposes pending, saved, and failed save states", async () => {
    let resolveSave: (() => void) | undefined;
    const save = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          resolveSave = resolve;
        }),
    );
    const model = openWebBaseUrlForm({ initialValue: "https://app.example", save });
    model.setDraft("https://web.example.test/");
    const pending = model.save();
    expect(model.getState()).toMatchObject({
      phase: { status: "saving" },
      canSubmit: false,
    });
    resolveSave?.();
    await pending;
    expect(model.getState()).toMatchObject({
      draft: "https://web.example.test",
      phase: { status: "saved" },
      canSubmit: true,
    });
    expect(save).toHaveBeenCalledWith("https://web.example.test");

    const failing = openWebBaseUrlForm({
      initialValue: "https://app.example",
      save: vi.fn(async () => {
        throw new Error("daemon rejected the save");
      }),
    });
    await failing.save();
    expect(failing.getState().phase).toEqual({
      status: "failed",
      message: "daemon rejected the save",
    });
    failing.setDraft("https://next.example");
    expect(failing.getState().phase).toEqual({ status: "idle" });
  });
});
