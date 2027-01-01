import { describe, expect, it } from "vitest";
import {
  projectDisplayNameFromProjectId,
  projectIconPlaceholderLabelFromDisplayName,
} from "./project-display-name";

describe("projectDisplayNameFromProjectId", () => {
  it("keeps the original ID when the repository name is missing", () => {
    expect(projectDisplayNameFromProjectId("remote:github.com/")).toBe("remote:github.com/");
  });

  it("shows owner and repo for GitHub remote ids", () => {
    expect(projectDisplayNameFromProjectId("remote:github.com/ByteTrue/byspace")).toBe(
      "ByteTrue/byspace",
    );
  });

  it("keeps a root label and drops trailing separators from local folder names", () => {
    expect(projectDisplayNameFromProjectId("/")).toBe("/");
    expect(projectDisplayNameFromProjectId("C:\\work\\设计\\")).toBe("设计");
  });

  it("shows the trailing directory name for local projects", () => {
    expect(projectDisplayNameFromProjectId("/Users/me/dev/paseo")).toBe("paseo");
  });
});

describe("projectIconPlaceholderLabelFromDisplayName", () => {
  it("distinguishes an absent icon label from a root folder", () => {
    expect(projectIconPlaceholderLabelFromDisplayName("   ")).toBe("");
    expect(projectIconPlaceholderLabelFromDisplayName(" / ")).toBe("/");
  });

  it("uses repo name instead of owner for GitHub-style display names", () => {
    expect(projectIconPlaceholderLabelFromDisplayName("getpaseo/paseo")).toBe("paseo");
  });

  it("returns the original display name when it has no path separator", () => {
    expect(projectIconPlaceholderLabelFromDisplayName("paseo")).toBe("paseo");
  });
});
