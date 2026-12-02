import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import test from "node:test";
import { normalizeWebTestTargets } from "./vitest-related-unit.mjs";

test("normalizes repo-relative, web-relative, and absolute paths into web-relative POSIX paths", () => {
  const root = mkdtempSync(path.join(tmpdir(), "byspace-vitest-related-"));
  const webRoot = path.join(root, "web");
  mkdirSync(path.join(webRoot, "src", "platform"), { recursive: true });
  const targetFile = path.join(webRoot, "src", "platform", "local-storage-async.ts");
  writeFileSync(targetFile, "");

  try {
    assert.deepEqual(
      normalizeWebTestTargets(["web/src/platform/local-storage-async.ts"], {
        repoRoot: root,
        webRoot,
        cwd: webRoot,
      }),
      ["src/platform/local-storage-async.ts"],
    );
    assert.deepEqual(
      normalizeWebTestTargets(["src/platform/local-storage-async.ts"], {
        repoRoot: root,
        webRoot,
        cwd: webRoot,
      }),
      ["src/platform/local-storage-async.ts"],
    );
    assert.deepEqual(
      normalizeWebTestTargets([targetFile, "docs/testing.md", "--bail=1"], {
        repoRoot: root,
        webRoot,
        cwd: root,
      }),
      ["src/platform/local-storage-async.ts"],
    );
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});
