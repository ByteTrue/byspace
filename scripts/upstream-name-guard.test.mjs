import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";

const repoRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");

// docs/glossary.md keeps the upstream name only in the README fork note, LICENSE copyright line,
// and CHANGELOG PR links. Meta/migration docs and this guard also name it while documenting the rule.
const ALLOWED_FILES = new Set([
  "README.md",
  "README.zh-CN.md",
  "LICENSE",
  "CHANGELOG.md",
  "docs/glossary.md",
  "docs/protocol-compatibility.md",
  "docs/providers.md",
  "scripts/upstream-name-guard.test.mjs",
]);

// Pre-existing occurrences frozen as ceilings so new upstream references fail immediately without
// blocking unrelated work; shrink toward zero as those files are touched.
const GRANDFATHERED_CEILINGS = {
  "internal/workspace/git.go": 1,
  "scripts/sync-release-notes-from-changelog.test.mjs": 2,
  "web/e2e/browser/add-project-flow.spec.ts": 4,
  "web/src/add-project-flow/model.test.ts": 22,
  "web/src/protocol/search/text-match.ts": 1,
  "web/src/protocol/search/text-match.test.ts": 2,
};

const EXTERNAL_PROVIDER_GUIDES = {
  "internal/providerinstallation/policy.go": "https://paseo.sh/docs/muse-code",
};

const TEXT_EXTENSIONS = new Set([
  ".cjs",
  ".css",
  ".go",
  ".html",
  ".js",
  ".json",
  ".jsonc",
  ".jsx",
  ".md",
  ".mjs",
  ".ps1",
  ".sh",
  ".ts",
  ".tsx",
  ".yaml",
  ".yml",
]);

function isTextCandidate(relativePath) {
  const base = relativePath.split("/").pop() ?? "";
  if (base === "LICENSE" || base === "Makefile" || base === "Dockerfile") return true;
  const dot = base.lastIndexOf(".");
  if (dot < 0) return false;
  return TEXT_EXTENSIONS.has(base.slice(dot).toLowerCase());
}

export function findUnexpectedUpstreamNameMatches(entries) {
  const violations = [];
  for (const { path, content } of entries) {
    if (ALLOWED_FILES.has(path)) continue;
    // A provider's published installation guide is an external address, not our brand.
    const guide = EXTERNAL_PROVIDER_GUIDES[path];
    const brandedContent = guide ? content.replace(guide, "") : content;
    const matches = brandedContent.match(/paseo/gi) ?? [];
    if (matches.length === 0) continue;
    const ceiling = GRANDFATHERED_CEILINGS[path] ?? 0;
    if (matches.length > ceiling) {
      violations.push({ path, count: matches.length, ceiling });
    }
  }
  return violations;
}

test("findUnexpectedUpstreamNameMatches flags new upstream references and respects ceilings", () => {
  const violations = findUnexpectedUpstreamNameMatches([
    { path: "README.md", content: "Forked from Paseo." },
    { path: "internal/agent/providers/claude.go", content: "// mirrors Paseo" },
    { path: "internal/workspace/git.go", content: "// Paseo\n// Paseo again" },
  ]);
  assert.deepEqual(violations, [
    { path: "internal/agent/providers/claude.go", count: 1, ceiling: 0 },
    { path: "internal/workspace/git.go", count: 2, ceiling: 1 },
  ]);
});

test("only the exact external provider guide is exempt, once in its owning module", () => {
  const url = "https://paseo.sh/docs/muse-code";
  assert.deepEqual(
    findUnexpectedUpstreamNameMatches([
      { path: "internal/providerinstallation/policy.go", content: url },
    ]),
    [],
  );
  assert.equal(
    findUnexpectedUpstreamNameMatches([
      { path: "internal/providerinstallation/policy.go", content: `${url} ${url}` },
      { path: "internal/providerinstallation/other.go", content: url },
      { path: "internal/providerinstallation/policy.go", content: "Paseo" },
    ]).length,
    3,
  );
});

test("tracked repository files introduce no new upstream name references outside docs/glossary.md", () => {
  const tracked = execFileSync("git", ["ls-files"], { cwd: repoRoot, encoding: "utf8" })
    .split(/\r?\n/)
    .filter(Boolean)
    .filter((rel) => rel !== "package-lock.json")
    .filter((rel) => isTextCandidate(rel))
    .filter((rel) => existsSync(join(repoRoot, rel)));

  const entries = tracked.map((rel) => ({
    path: rel,
    content: readFileSync(join(repoRoot, rel), "utf8"),
  }));
  const violations = findUnexpectedUpstreamNameMatches(entries);
  assert.deepEqual(
    violations,
    [],
    `unexpected upstream name references outside allowlist (see docs/glossary.md): ${JSON.stringify(violations)}`,
  );
});
