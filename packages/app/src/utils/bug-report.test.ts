import { describe, expect, it } from "vitest";

import { buildBugReportUrl } from "./bug-report";

describe("buildBugReportUrl", () => {
  it("names the running Nightly in the bug report form", () => {
    expect(buildBugReportUrl("0.21.4-nightly.20261214.1")).toBe(
      "https://github.com/ByteTrue/byspace/issues/new?template=bug-report.yml&byspace-version=0.21.4-nightly.20261214.1",
    );
  });

  it("opens the bug report form without a version when it is unknown", () => {
    expect(buildBugReportUrl(null)).toBe(
      "https://github.com/ByteTrue/byspace/issues/new?template=bug-report.yml",
    );
  });
});
