import { describe, expect, it } from "vitest";
import { arrangeShownFirst, countShownModels, toggleShownModel } from "./shown-models";

describe("shownModels", () => {
  it("toggles models in selection order", () => {
    const step1 = toggleShownModel([], "b");
    expect(step1).toEqual(["b"]);
    const step2 = toggleShownModel(step1, "a");
    expect(step2).toEqual(["b", "a"]);
    const step3 = toggleShownModel(step2, "b");
    expect(step3).toEqual(["a"]);
  });

  it("arranges shown models first in user order followed by remaining catalog models", () => {
    const models = [{ id: "a" }, { id: "b" }, { id: "c" }];
    expect(arrangeShownFirst(models, ["c", "a", "missing"])).toEqual([
      { id: "c" },
      { id: "a" },
      { id: "b" },
    ]);
  });

  it("counts only shown models present in the catalog", () => {
    expect(countShownModels([{ id: "a" }, { id: "b" }], ["a", "missing"])).toBe(1);
  });
});
