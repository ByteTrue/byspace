import { execFileSync, spawnSync } from "node:child_process";
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";

// go test -list prints top-level names in registration order. Interleave
// adjacent cases so one file's long-running integration tests do not pile up.
export function serverShard(output, index, count) {
  if (!Number.isInteger(index) || !Number.isInteger(count) || index < 1 || index > count)
    throw Error("Invalid server shard");
  const names = output.split(/\r?\n/).filter((line) => /^(Test|Example|Fuzz)/.test(line));
  if (names.some((name) => !/^[\p{L}\p{Nd}_]+$/u.test(name)))
    throw Error("Unexpected Go test name");
  const selected = names.filter((_, i) => i % count === index - 1);
  if (!selected.length) throw Error("Empty server test shard");
  return "^(" + selected.join("|") + ")$";
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const pkg = "./internal/server";
  const list = execFileSync("go", ["test", pkg, "-list", ".*"], { encoding: "utf8" });
  const pattern = serverShard(list, Number(process.argv[2]), Number(process.argv[3]));
  const result = spawnSync("go", ["test", pkg, "-run", pattern], { stdio: "inherit" });
  if (result.error) throw result.error;
  process.exitCode = result.status ?? 1;
}
