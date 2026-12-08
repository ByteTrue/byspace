import { readFileSync } from "node:fs";

import { isMainModule } from "./is-main-module.mjs";

// A temporary marker in a commit subject is meant to be erased before the branch lands, and nothing
// erases it: the subject is the one line that survives a squash, and it is what `git log` and the
// release notes read. Nothing blocked "feat(mcp-hub): image form (wip)" from reaching a branch that
// was then merged (953b7588e), so the commit-msg hook rejects the markers here.
//
// git runs commit-msg for `git commit --fixup` and `--squash` too, so those now need --no-verify.
const SUBJECT_MARKERS = [
  { pattern: /(^|[^a-z0-9])wip([^a-z0-9]|$)/i, label: "WIP" },
  { pattern: /^(fixup|squash|amend)!/, label: "autosquash" },
];

// Returns a description of what is wrong with the commit message, or null when it is fine.
export function commitMessageProblem(message) {
  const subject = message.split("\n", 1)[0].trim();
  for (const { pattern, label } of SUBJECT_MARKERS) {
    if (pattern.test(subject)) return `${label} marker in the commit subject: ${subject}`;
  }
  return null;
}

if (isMainModule(import.meta.url)) {
  const file = process.argv[2];
  if (!file) {
    console.error("usage: commit-msg-guard.mjs <commit message file>");
    process.exit(2);
  }
  const problem = commitMessageProblem(readFileSync(file, "utf8"));
  if (problem) {
    console.error(`commit-msg: ${problem}`);
    console.error(
      "Rewrite the subject. A temporary marker outlives the branch it was written on; use --no-verify only when the commit really is temporary.",
    );
    process.exit(1);
  }
}
