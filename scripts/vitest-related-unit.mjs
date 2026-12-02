#!/usr/bin/env node
import { spawnSync } from "node:child_process";
import { existsSync } from "node:fs";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const WEB_ROOT = path.join(REPO_ROOT, "web");

/**
 * Normalizes repo-relative, web-relative, or absolute paths into POSIX paths
 * rooted inside `web/` so `vitest related` accepts both `{staged_files}` from
 * lefthook and `src/...` paths run inside `web/`.
 */
export function normalizeWebTestTargets(args, options = {}) {
  const repoRoot = options.repoRoot ?? REPO_ROOT;
  const webRoot = options.webRoot ?? path.join(repoRoot, "web");
  const cwd = options.cwd ?? process.cwd();
  const normalized = [];
  for (const raw of args) {
    if (!raw || raw.startsWith("-")) continue;
    const candidateFromCwd = path.resolve(cwd, raw);
    const candidateFromRepo = path.resolve(repoRoot, raw);
    let abs = path.isAbsolute(raw) ? raw : candidateFromCwd;
    if (!path.isAbsolute(raw)) {
      if (
        candidateFromRepo.startsWith(webRoot + path.sep) &&
        !candidateFromCwd.startsWith(webRoot + path.sep)
      ) {
        abs = candidateFromRepo;
      } else if (!existsSync(candidateFromCwd) && existsSync(candidateFromRepo)) {
        abs = candidateFromRepo;
      }
    }
    const rel = path.relative(webRoot, abs);
    if (!rel || rel.startsWith("..") || path.isAbsolute(rel)) continue;
    normalized.push(rel.replaceAll("\\", "/"));
  }
  return [...new Set(normalized)];
}

const invokedDirectly = process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href;

if (invokedDirectly) {
  const targets = normalizeWebTestTargets(process.argv.slice(2));
  if (targets.length === 0) {
    process.exit(0);
  }
  const vitestCli = path.join(REPO_ROOT, "node_modules", "vitest", "vitest.mjs");
  const res = spawnSync(
    process.execPath,
    [
      vitestCli,
      "related",
      "--project",
      "unit",
      "--run",
      "--bail=1",
      "--passWithNoTests",
      ...targets,
    ],
    {
      cwd: WEB_ROOT,
      stdio: "inherit",
    },
  );
  process.exit(res.status ?? 1);
}
