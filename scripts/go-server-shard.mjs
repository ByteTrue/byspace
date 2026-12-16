import { execFileSync, spawnSync } from "node:child_process";
import { isMainModule } from "./is-main-module.mjs";
import { partition, timings } from "./ci-shards.mjs";

export function serverShard(output, index, count) {
  if (!Number.isInteger(index) || index < 1 || index > count) throw Error("Invalid server shard");
  const names = output.split(/\r?\n/).filter((line) => /^(Test|Example|Fuzz)/.test(line));
  if (
    names.some((name) => !/^[\p{L}\p{Nd}_]+$/u.test(name)) ||
    new Set(names).size !== names.length
  )
    throw Error("Unexpected Go test name");
  const weights = new Map(names.map((name) => [name, timings.server[name] ?? 390]));
  const selected = new Set(partition(weights, count)[index - 1].names);
  return "^(" + names.filter((name) => selected.has(name)).join("|") + ")$";
}

if (isMainModule(import.meta.url)) {
  const [index, count, flag] = process.argv.slice(2);
  if (flag !== undefined && flag !== "--race") throw Error("Unknown option: " + flag);
  // List with exactly the same build tags as the run, including race-only tests.
  const args = ["test", ...(flag ? ["-race"] : []), "./internal/server", "-count=1"];
  const list = execFileSync("go", [...args, "-list", ".*"], { encoding: "utf8" });
  const pattern = serverShard(list, Number(index), Number(count));
  const result = spawnSync("go", [...args, "-run", pattern], { stdio: "inherit" });
  if (result.error) throw result.error;
  process.exitCode = result.status ?? 1;
}
