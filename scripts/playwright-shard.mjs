import { readFileSync, writeFileSync } from "node:fs";
import { relative, sep } from "node:path";
import { partition, timings } from "./ci-shards.mjs";
import { isMainModule } from "./is-main-module.mjs";

const manifest = new URL("../.dev/browser-tests.json", import.meta.url);

export function browserShard(files, shard) {
  if (!/^\d+\/\d+$/.test(shard)) throw Error("Invalid browser shard");
  const [index, count] = shard.split("/").map(Number);
  if (index < 1 || index > count) throw Error("Invalid browser shard");
  const weights = new Map(
    Object.entries(files).map(([name, ids]) => [
      name,
      ids.length * (timings.browser[name] ?? timings.browserDefault),
    ]),
  );
  // Give shard one, which also exercises relay deployment, the lightest bin.
  return partition(weights, count).sort((a, b) => a.ms - b.ms)[index - 1].names;
}

export function fileFilter(names) {
  // Playwright accepts /regexp/ as a case-sensitive file filter. Anchor at the
  // project directory so e.g. nested/a.spec.ts cannot also match a.spec.ts.
  const escaped = names.map((name) => name.replace(/[.*+?^$()|[\]{}\\]/g, "\\$&"));
  return "//e2e/browser/(?:" + escaped.join("|") + ")$/";
}

function selection() {
  const files = JSON.parse(readFileSync(manifest, "utf8"));
  const names = browserShard(files, process.env.PLAYWRIGHT_SHARD);
  return { names, ids: names.flatMap((name) => files[name]) };
}

// The build lists the browser project once. Check the actual collection against
// that same inventory on each runner, including skipped tests and nested suites.
export default class BrowserInventory {
  onBegin(config, suite) {
    this.files = {};
    for (const project of suite.suites) {
      for (const file of project.suites) {
        const name = relative(config.rootDir, file.location.file).split(sep).join("/");
        this.files[name] = file.allTests().map((test) => test.id);
      }
    }
  }

  onEnd(result) {
    if (result.status !== "passed") return;
    try {
      const ids = Object.values(this.files).flat();
      if (!ids.length || new Set(ids).size !== ids.length)
        throw Error("Empty or duplicate browser tests");
      if (!process.env.PLAYWRIGHT_SHARD) {
        writeFileSync(manifest, JSON.stringify(this.files));
        console.log("Collected " + ids.length + " browser tests");
        return;
      }
      const expected = new Set(selection().ids);
      if (expected.size !== ids.length || ids.some((id) => !expected.has(id)))
        throw Error("Browser tests differ from the shard plan");
      console.log("Verified " + ids.length + " browser tests");
    } catch (error) {
      // Playwright swallows reporter exceptions. Override the result explicitly.
      console.error(error);
      return { status: "failed" };
    }
  }
}

if (isMainModule(import.meta.url)) console.log(fileFilter(selection().names));
