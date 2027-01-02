import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { checkPinnedNotices, pinnedNotice } from "./npm-notices.mjs";

const locked = JSON.parse(readFileSync("package-lock.json", "utf8")).packages;
const versions = JSON.parse(readFileSync("third_party/npm/sources.json", "utf8"));
const rows = [];
for (const [packagePath, lock] of Object.entries(locked)) {
  const component = packagePath.split("node_modules/").at(-1) + "@" + lock.version;
  if (!Object.hasOwn(versions, component)) continue;
  const { text, ...notice } = pinnedNotice(component, lock, "MIT");
  rows.push({ entry: { component, packagePath, license: "MIT", ...notice }, text });
}
const entries = rows.map((r) => r.entry);
const text = rows.map((r) => "=== " + r.entry.component + " ===\n" + r.text).join("\n\n");

test("ten npm versions resolve to nine upstream notices and two flagged directories", () => {
  assert.equal(new Set(entries.map((e) => e.component)).size, 10);
  assert.equal(entries.length, 11);
  for (const row of rows) {
    const { component, provenance } = row.entry;
    assert.match(provenance.gitHead, /^[0-9a-f]{40}$/);
    assert.ok(
      provenance.source.includes(
        "/" +
          (component === "standard-navigation@0.0.5"
            ? provenance.licenseCommit
            : provenance.gitHead) +
          "/",
      ),
    );
    assert.equal(
      provenance.registry,
      "https://registry.npmjs.org/" +
        component.slice(0, component.lastIndexOf("@")).replace("/", "%2f") +
        "/" +
        component.split("@").at(-1),
    );
    if (row.entry.review) {
      assert.doesNotMatch(row.text, /Permission is hereby granted|Copyright \(c\)/i);
      assert.ok(provenance.source.endsWith("/package.json"));
    } else {
      assert.ok(provenance.source.endsWith("/LICENSE"));
      assert.match(row.text, /Permission is hereby granted/);
      let owner = "Meta Platforms";
      if (component.startsWith("@radix-ui/")) owner = "WorkOS";
      else if (component.startsWith("expo-router@")) owner = "650 Industries";
      else if (component === "standard-navigation@0.0.5") owner = "React Navigation Contributors";
      assert.ok(row.text.includes(owner));
    }
  }
  assert.deepEqual(
    entries
      .filter((e) => e.review)
      .map((e) => e.component)
      .sort(),
    ["html-parse-stringify@3.0.1", "react-native-unistyles@3.2.4"],
  );
  checkPinnedNotices(entries, text, locked);
});

test("unknown versions, different package contents and changed declarations require review", () => {
  const e = entries[0],
    lock = locked[e.packagePath];
  assert.throws(() => pinnedNotice(e.component + ".1", lock, "MIT"), /Review npm/);
  assert.throws(
    () => pinnedNotice(e.component, { ...lock, integrity: "changed" }, "MIT"),
    /Review npm/,
  );
  assert.throws(() => pinnedNotice(e.component, lock, "ISC"), /Review npm/);
});

test("the notice text, source and outstanding review cannot silently change", () => {
  assert.throws(
    () => checkPinnedNotices(entries, text.replace("Meta Platforms", "Changed"), locked),
    /Incorrect npm/,
  );
  const changed = structuredClone(entries);
  changed[0].provenance.source = "other";
  assert.throws(() => checkPinnedNotices(changed, text, locked), /Incorrect npm/);
  const omitted = structuredClone(entries);
  delete omitted.find((e) => e.review).review;
  assert.throws(() => checkPinnedNotices(omitted, text, locked), /Incorrect npm/);
});

test("Expo fork has its own Apache text and modification record", async () => {
  const { expoHelmetNotice } = await import("./npm-notices.mjs");
  const { component, record, text: notice } = expoHelmetNotice();
  assert.equal(component, "react-helmet-async@2.0.4");
  assert.equal(record.modified, true);
  assert.match(notice, /remove the dependency on .react-dom./);
  assert.match(notice, /react@19/);
  assert.match(notice, /Apache License\s+Version 2.0/);
});

test("standard-navigation 0.0.5 uses the exact later license confirmed for earlier versions", () => {
  const { entry, text: notice } = rows.find(
    (r) => r.entry.component === "standard-navigation@0.0.5",
  );
  const p = entry.provenance;
  assert.equal(p.gitHead, "0016fae7800b9f27bab91326697b740a6d2266dc");
  assert.equal(p.licenseCommit, "33f3d3c976a24bad9fe32583939318bc143fa41b");
  assert.equal(
    p.source,
    "https://raw.githubusercontent.com/react-navigation/standard-navigation/33f3d3c976a24bad9fe32583939318bc143fa41b/LICENSE",
  );
  assert.equal(p.sha256, "77aa111867b23a7dd45fd66c958c410a0a4b09f2f49e1ea0c16af01d1582d291");
  assert.equal(
    p.confirmation,
    "https://github.com/react-navigation/standard-navigation/issues/7#issuecomment-6474665803",
  );
  assert.equal(entry.review, undefined);
  assert.ok(notice.includes(p.confirmation));
  assert.ok(notice.includes("Copyright (c) 2026 React Navigation Contributors"));
  const changed = structuredClone(entries);
  delete changed.find((e) => e.component === entry.component).provenance.confirmation;
  assert.throws(() => checkPinnedNotices(changed, text, locked), /Incorrect npm notice/);
  assert.throws(
    () => checkPinnedNotices(entries, text.replace(p.confirmation, ""), locked),
    /Incorrect npm notice/,
  );
});
