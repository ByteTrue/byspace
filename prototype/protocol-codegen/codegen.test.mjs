import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { createJiti } from "jiti";
import { generateArtifacts, loadContract, validateContract } from "./generate.mjs";

const HERE = dirname(fileURLToPath(import.meta.url));
const ROOT = resolve(HERE, "../..");
const CASES = JSON.parse(readFileSync(resolve(HERE, "cases.json"), "utf8"));
const contract = loadContract(resolve(HERE, "contract.json"));

const canonical = (value) =>
  JSON.stringify(value, (key, item) => {
    if (item && typeof item === "object" && !Array.isArray(item)) {
      return Object.fromEntries(
        Object.keys(item)
          .sort()
          .map((name) => [name, item[name]]),
      );
    }
    return item;
  });

test("contract validation rejects non-structural defaults and unknown refs", () => {
  const base = structuredClone(contract);
  base.types.DaemonPermission = { kind: "enum", values: ["a"] };
  base.types.ProviderSnapshotEntry.fields.find((f) => f.name === "provider").type = {
    kind: "ref",
    name: "MissingType",
  };
  assert.throws(() => validateContract(base), /unknown ref MissingType/);

  const withContainerDefault = structuredClone(contract);
  withContainerDefault.types.FirstAgentContext.fields.find(
    (f) => f.name === "attachments",
  ).default = [];
  assert.throws(() => validateContract(withContainerDefault), /primitive leaves only/);

  const withUnsupportedPattern = structuredClone(contract);
  withUnsupportedPattern.types.ServerInfoPayload.fields.find(
    (f) => f.name === "serverId",
  ).type.pattern = "^srv_";
  assert.throws(() => validateContract(withUnsupportedPattern), /unsupported string pattern/);
});

test("generation is deterministic and matches committed generated artifacts", () => {
  const first = generateArtifacts(contract);
  const second = generateArtifacts(loadContract(resolve(HERE, "contract.json")));
  assert.equal(first.typescript, second.typescript);
  assert.equal(first.go, second.go);
  assert.equal(
    first.typescript,
    readFileSync(resolve(HERE, "generated/protocol_validator.gen.ts"), "utf8"),
  );
  assert.equal(first.go, readFileSync(resolve(HERE, "generated/protocol_dto.go"), "utf8"));
});

test("generated TypeScript validator matches current Zod schemas on structural cases", async () => {
  const jiti = createJiti(import.meta.url, { moduleCache: false });
  const messages = {
    ...(await jiti.import(resolve(ROOT, "web/src/protocol/messages.ts"))),
    ...(await jiti.import(resolve(ROOT, "web/src/protocol/server-info.ts"))),
  };
  const generated = await jiti.import(resolve(HERE, "generated/protocol_validator.gen.ts"));
  const summaries = {};
  for (const [message, cfg] of Object.entries(CASES.messages)) {
    const zodSchema = messages[cfg.zodSchema];
    const generatedSchema = generated.prototypeSchemas[message];
    let total = 0;
    let equivalent = 0;
    let pureTotal = 0;
    let pureEquivalent = 0;
    let mismatchesNonImpure = 0;
    for (const c of cfg.cases) {
      total++;
      const expectedCurrent = c.kind === "positive";
      const expectedStructural = c.structural !== "reject";
      const zod = zodSchema.safeParse(c.input);
      const gen = generatedSchema.safeParse(c.input);
      assert.equal(zod.success, expectedCurrent, `${message}/${c.id} corpus kind matches Zod`);
      assert.equal(
        gen.success,
        expectedStructural,
        `${message}/${c.id} generator matches structural`,
      );
      const sameAcceptance = zod.success === gen.success;
      const sameOutput = zod.success && gen.success && canonical(zod.data) === canonical(gen.data);
      const zodPaths = zod.success ? [] : zod.error.issues.map((issue) => issue.path.join("."));
      const genPaths = gen.success ? [] : gen.error.issues.map((issue) => issue.path.join("."));
      const samePaths =
        !zod.success &&
        !gen.success &&
        canonical([...zodPaths].sort()) === canonical([...genPaths].sort());
      const caseEquivalent = sameAcceptance && (zod.success ? sameOutput : samePaths);
      if (caseEquivalent) equivalent++;
      const impure = (c.tags ?? []).some((tag) => tag.startsWith("impure:"));
      if (!impure) {
        pureTotal++;
        if (caseEquivalent) pureEquivalent++;
        else mismatchesNonImpure++;
      }
    }
    assert.equal(mismatchesNonImpure, 0, `${message} has no pure structural mismatches`);
    summaries[message] = { total, equivalent, pureTotal, pureEquivalent };
  }
  assert.deepEqual(summaries.server_info, {
    total: 18,
    equivalent: 18,
    pureTotal: 18,
    pureEquivalent: 18,
  });
  assert.deepEqual(summaries["workspace.worktree.create.request"], {
    total: 25,
    equivalent: 25,
    pureTotal: 25,
    pureEquivalent: 25,
  });
  assert.deepEqual(summaries.providers_snapshot_update, {
    total: 21,
    equivalent: 21,
    pureTotal: 21,
    pureEquivalent: 21,
  });
});

test("generated Go DTO compiles and exposes the real shape", () => {
  const build = spawnSync("go", ["build", "./prototype/protocol-codegen/generated"], {
    cwd: ROOT,
    encoding: "utf8",
  });
  assert.equal(build.status, 0, build.stderr);
  const harness = spawnSync(
    "go",
    ["run", "./prototype/protocol-codegen/harness", "prototype/protocol-codegen/cases.json"],
    { cwd: ROOT, encoding: "utf8" },
  );
  assert.equal(harness.status, 0, harness.stderr);
  const report = JSON.parse(harness.stdout);
  const byMessage = Object.fromEntries(
    report.messages.map((entry) => [
      entry.message,
      Object.fromEntries(entry.results.map((result) => [result.id, result])),
    ]),
  );
  assert.equal(byMessage.server_info["server_info-minimal"].decoded, true);
  assert.equal(byMessage.server_info["server_info-real-daemon"].decoded, true);
  assert.equal(
    byMessage.server_info["server_info-real-daemon"].output.sourceId,
    undefined,
    "DTO alone drops passthrough unknown keys",
  );
  assert.equal(byMessage["workspace.worktree.create.request"]["worktree-minimal"].decoded, true);
  assert.equal(
    byMessage.providers_snapshot_update["snapshot-full-nested-and-defaults"].decoded,
    true,
  );
  assert.equal(
    byMessage.providers_snapshot_update["snapshot-full-nested-and-defaults"].output.payload
      .entries[1].enabled,
    undefined,
    "DTO alone does not apply leaf defaults",
  );
});
