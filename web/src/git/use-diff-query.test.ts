import { expect, it } from "vitest";
import { normalizeCheckoutDiffCompare } from "./use-diff-query";

it.each(["refs/heads/", "refs/remotes/origin/"])(
  "keeps the exact %s comparison target",
  (prefix) => {
    const baseRef = prefix + "release\u00a0";
    const comparison = normalizeCheckoutDiffCompare({ mode: "base", baseRef });
    expect(comparison.baseRef).toBe(baseRef);
  },
);
