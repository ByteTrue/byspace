// Check the actual Go module closure of one production target at a time.
// Identical Go BSD notices are intentionally shared by the runtime and x/*.
import { execFileSync } from "node:child_process";
import { readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";

const source = (file) => readFileSync(file, "utf8").replaceAll("\r\n", "\n").trimEnd();
const notices = new Set(
  readdirSync("third_party")
    .filter((name) => /\.(LICENSE|NOTICE)$/.test(name))
    .map((name) => source(join("third_party", name))),
);
const go = (...args) => execFileSync("go", args, { encoding: "utf8" }).trim();
const deps = go(
  "list",
  "-tags",
  "desktop,production",
  "-deps",
  "-f",
  "{{if and .Module (not .Module.Main)}}{{.Module.Path}}\t{{.Module.Dir}}{{end}}",
  "./cmd/byspace",
);
const modules = new Map(
  deps
    .split(/\r?\n/)
    .filter(Boolean)
    .map((line) => line.split("\t")),
);
modules.set("Go runtime", go("env", "GOROOT"));
for (const [name, dir] of modules) {
  const files = readdirSync(dir).filter((file) => /^(LICENSE|NOTICE)(\.(txt|md))?$/i.test(file));
  if (!files.length) throw Error("Review license location for " + name);
  for (const file of files) {
    const found = notices.has(source(join(dir, file)));
    console.log(name, file, found ? "matched" : "missing");
    if (!found) process.exitCode = 1;
  }
}
