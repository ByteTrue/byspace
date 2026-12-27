import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const serverDir = join(root, "internal/server");
const owner = "agent_record.go";

// managedAgent.record is guarded by recordMu, so every read and write goes through recordSnapshot,
// mutateRecord or replaceRecord in agent_record.go. A direct field access takes the record without
// the lock, which is the data race the daemon had.
const directAccess = [/\bmp\.record\b/, /\.record\s*=[^=]/, /\]\.record\b/];

test("only the record accessors touch managedAgent.record", () => {
  const offenders = [];
  for (const name of readdirSync(serverDir).filter((entry) => entry.endsWith(".go"))) {
    if (name === owner) {
      continue;
    }
    const source = readFileSync(join(serverDir, name), "utf8");
    source.split("\n").forEach((line, index) => {
      if (directAccess.some((pattern) => pattern.test(line))) {
        offenders.push(`${name}:${index + 1}: ${line.trim()}`);
      }
    });
  }
  assert.deepEqual(offenders, []);
});
