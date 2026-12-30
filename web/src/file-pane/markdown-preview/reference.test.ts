import { expect, it } from "vitest";
import { documentReference } from "./reference";

it("resolves literal document siblings and line links without widening the workspace", () => {
  const document = { cwd: "/work ", path: "docs/ 雪 /guide.md" };
  expect(documentReference(document, "%20a%20雪.png%20")).toEqual({ path: "docs/ 雪 / a 雪.png " });
  expect(documentReference(document, "../example%20file.ts#L12-L15")).toEqual({
    path: "docs/example file.ts",
    lineStart: 12,
    lineEnd: 15,
  });
  expect(documentReference(document, "./nested/file.ts:8")).toEqual({
    path: "docs/ 雪 /nested/file.ts",
    lineStart: 8,
  });
  expect(documentReference(document, "literal%3A42")).toEqual({ path: "docs/ 雪 /literal:42" });
  expect(documentReference({ ...document, path: "/work /docs/readme.md" }, "./a%23b.png")).toEqual({
    path: "docs/a#b.png",
  });
  expect(documentReference({ ...document, path: "/elsewhere/docs/readme.md" }, "a.png")).toBeNull();
  for (const value of [
    "../../../other",
    "%2e%2e/../../escape",
    "//remote/img",
    "/root",
    "%2Froot",
    "C:/other",
    "C:%5Cfile",
    "~/image",
    "https://app/image",
    "file:///x",
    "bad%XX",
    "a%00",
    "..%5Csecret",
    "./",
    "a?query",
    "a/#L2",
    "./a%2Fb",
  ])
    expect(documentReference(document, value), value).toBeNull();
});

it("opens a line in the current document without changing its literal name", () => {
  const document = { cwd: "C:/work", path: "folder/a%23 b.md" };
  expect(documentReference(document, "#L13")).toEqual({ path: "folder/a%23 b.md", lineStart: 13 });
  expect(documentReference(document, "#L0")).toBeNull();
  expect(documentReference(document, "%23L13")).toEqual({ path: "folder/#L13" });
});
