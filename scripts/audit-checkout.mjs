import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import fs from "node:fs";
import path from "node:path";

const REPOSITORY_ENV = [
  "GIT_DIR",
  "GIT_WORK_TREE",
  "GIT_INDEX_FILE",
  "GIT_COMMON_DIR",
  "GIT_OBJECT_DIRECTORY",
  "GIT_ALTERNATE_OBJECT_DIRECTORIES",
  "GIT_PREFIX",
  "GIT_NAMESPACE",
];

function cleanGitEnvironment() {
  const env = { ...process.env };
  for (const key of REPOSITORY_ENV) delete env[key];
  return env;
}

function git(root, args, encoding) {
  const options = {
    cwd: root,
    env: cleanGitEnvironment(),
    maxBuffer: 64 * 1024 * 1024,
    stdio: ["ignore", "pipe", "pipe"],
  };
  if (encoding !== undefined) options.encoding = encoding;
  return execFileSync("git", args, options);
}

// A Go audit compiles binaries and then runs some tests that read source files
// from the package directory. A merge or edit during that window can pair
// current files with older binaries, so capture the source state as well.
export function captureCheckoutState(root) {
  try {
    const head = git(root, ["rev-parse", "HEAD"], "utf8").trim();
    const diff = git(root, ["diff", "HEAD", "--binary", "--no-ext-diff", "--no-textconv"]);
    const untracked = git(root, ["ls-files", "--others", "--exclude-standard", "-z"], "utf8")
      .split("\0")
      .filter(Boolean)
      .sort();
    const hash = createHash("sha256");
    hash.update(diff);
    for (const relative of untracked) {
      const file = path.join(root, relative);
      hash.update(`\0${JSON.stringify(relative)}\0`);
      let stat;
      try {
        stat = fs.lstatSync(file);
      } catch (error) {
        if (error.code === "ENOENT") continue;
        throw error;
      }
      if (stat.isSymbolicLink()) {
        hash.update(`link:${fs.readlinkSync(file)}`);
      } else if (stat.isFile()) {
        hash.update(fs.readFileSync(file));
      } else {
        hash.update("other");
      }
    }
    return { head, fingerprint: hash.digest("hex") };
  } catch {
    return null;
  }
}

export function checkoutChanged(before, after) {
  if (!before || !after) return false;
  return before.head !== after.head || before.fingerprint !== after.fingerprint;
}
