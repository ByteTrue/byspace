import { describe, expect, test } from "vitest";
import playwrightConfig from "../../playwright.config";

function namedProject(name: string) {
  const project = playwrightConfig.projects?.find((candidate) => candidate.name === name);
  if (!project) throw new Error(`Playwright project '${name}' is missing`);
  return project;
}

describe("Playwright projects", () => {
  test("keeps the browser project on the desktop suite and device", () => {
    expect(playwrightConfig.testDir).toBe("./e2e/browser");

    const browser = namedProject("browser");
    expect(browser.testDir).toBeUndefined();
    expect(browser.testIgnore).toEqual(["**/*.real.spec.ts"]);
    expect(browser.use?.isMobile).toBe(false);
    expect(browser.use?.hasTouch).toBe(false);
    expect(browser.use?.viewport?.width).toBeGreaterThanOrEqual(1024);
  });

  test("runs only dedicated compact specs in the mobile viewport project", () => {
    const compact = namedProject("compact");
    expect(compact.testDir).toBe("./e2e/compact");
    expect(compact.testMatch).toEqual(["**/*.spec.ts"]);
    expect(compact.use?.isMobile).toBe(true);
    expect(compact.use?.hasTouch).toBe(true);
    expect(compact.use?.viewport?.width).toBeLessThan(768);
  });
});
