#!/usr/bin/env node
/* eslint-disable complexity, max-depth -- Prototype evidence runner; branches mirror contract cases. */
// One-click runner for issue #403 (H2) prototype. Generates twice, compiles, compares TS and Go
// artifacts against the real schemas/fixtures, measures cost, and writes evidence/report.{json,md}.
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { spawnSync } from "node:child_process";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { gzipSync } from "node:zlib";
import { createJiti } from "jiti";
import { loadContract, generateArtifacts } from "./generate.mjs";

const HERE = dirname(fileURLToPath(import.meta.url));
const ROOT = resolve(HERE, "../..");
const SCRATCH = resolve(ROOT, ".tmp/protocol-codegen");
const GENERATED = resolve(HERE, "generated");
const EVIDENCE = resolve(HERE, "evidence");
const CASES_PATH = resolve(HERE, "cases.json");

const sha256 = (data) => createHash("sha256").update(data).digest("hex");
const now = () => performance.now();
const roundMs = (ms) => Math.round(ms * 100) / 100;
const median = (values) => {
  const sorted = [...values].sort((a, b) => a - b);
  return sorted[Math.floor(sorted.length / 2)];
};

function run(command, args, options = {}) {
  const start = now();
  const result = spawnSync(command, args, {
    cwd: ROOT,
    encoding: "utf8",
    maxBuffer: 16 * 1024 * 1024,
    ...options,
  });
  const elapsedMs = roundMs(now() - start);
  if (result.error) throw result.error;
  if (result.status !== 0 && !options.allowFailure) {
    throw new Error(
      `${command} ${args.join(" ")} failed (${result.status}):\n${result.stdout}\n${result.stderr}`,
    );
  }
  return { status: result.status, stdout: result.stdout, stderr: result.stderr, elapsedMs };
}

function stableKeyOrder(value) {
  if (Array.isArray(value)) return value.map(stableKeyOrder);
  if (value && typeof value === "object") {
    const out = {};
    for (const key of Object.keys(value).sort()) out[key] = stableKeyOrder(value[key]);
    return out;
  }
  return value;
}

const canonicalJson = (value) => JSON.stringify(stableKeyOrder(value));

function diffJsonPaths(left, right, path = [], out = []) {
  if (out.length >= 30) return out;
  if (left === right) return out;
  if (
    left &&
    right &&
    typeof left === "object" &&
    typeof right === "object" &&
    Array.isArray(left) === Array.isArray(right)
  ) {
    const keys = new Set([...Object.keys(left), ...Object.keys(right)]);
    for (const key of [...keys].sort()) {
      diffJsonPaths(left[key], right[key], [...path, key], out);
      if (out.length >= 30) break;
    }
    return out;
  }
  out.push(path.length ? path : ["$"]);
  return out;
}

function artifactStats(text) {
  const normalized = text.replaceAll("\r\n", "\n");
  return {
    bytes: Buffer.byteLength(text, "utf8"),
    gzipBytes: gzipSync(Buffer.from(text, "utf8")).length,
    lines: normalized.endsWith("\n")
      ? normalized.split("\n").length - 1
      : normalized.split("\n").length,
    sha256: sha256(text),
  };
}

function writeArtifactSnapshot(snapshot) {
  mkdirSync(GENERATED, { recursive: true });
  const tsPath = join(GENERATED, "protocol_validator.gen.ts");
  const goPath = join(GENERATED, "protocol_dto.go");
  const previousTs = existsSync(tsPath) ? readFileSync(tsPath, "utf8") : null;
  const previousGo = existsSync(goPath) ? readFileSync(goPath, "utf8") : null;
  writeFileSync(tsPath, snapshot.ts);
  writeFileSync(goPath, snapshot.go);
  return {
    tsChanged: previousTs !== snapshot.ts,
    goChanged: previousGo !== snapshot.go,
  };
}

function measureDeterminism(contractPath) {
  const runs = 3;
  const outDirs = [];
  const generationMs = [];
  for (let i = 0; i < runs; i++) {
    const outDir = join(SCRATCH, `gen-run-${i + 1}`);
    outDirs.push(outDir);
    const result = run(process.execPath, [
      resolve(HERE, "generate.mjs"),
      "--contract",
      contractPath,
      "--out-dir",
      outDir,
    ]);
    generationMs.push(result.elapsedMs);
  }
  const snapshots = outDirs.map((dir) => ({
    ts: readFileSync(join(dir, "protocol_validator.gen.ts"), "utf8"),
    go: readFileSync(join(dir, "protocol_dto.go"), "utf8"),
  }));
  const identical = snapshots.every(
    (snapshot) => snapshot.ts === snapshots[0].ts && snapshot.go === snapshots[0].go,
  );
  if (!identical) throw new Error("generator output is not deterministic across runs");
  return {
    contract: { sha256: sha256(readFileSync(contractPath, "utf8")) },
    snapshots: snapshots[0],
    report: {
      runs,
      identical,
      generationMs,
      medianGenerationMs: median(generationMs),
      hashes: {
        typescript: sha256(snapshots[0].ts),
        go: sha256(snapshots[0].go),
      },
    },
  };
}

function measureCompile(artifacts) {
  const tsconfig = resolve(HERE, "tsconfig.json");
  const tscBin = resolve(ROOT, "node_modules/typescript/bin/tsc");
  if (!existsSync(tscBin) && !existsSync(tscBin + ".js")) {
    throw new Error("typescript compiler not found in node_modules");
  }
  const tsRuns = [];
  for (let i = 0; i < 3; i++) {
    const result = run(process.execPath, [tscBin, "-p", tsconfig, "--pretty", "false"]);
    if (result.stdout.trim() || result.stderr.trim()) {
      throw new Error(`tsc produced diagnostics:\n${result.stdout}\n${result.stderr}`);
    }
    tsRuns.push(result.elapsedMs);
  }

  const coldCache = join(SCRATCH, "gocache-cold");
  rmSync(coldCache, { recursive: true, force: true });
  const goEnv = { ...process.env };
  const cold = run("go", ["build", "./prototype/protocol-codegen/generated"], {
    env: { ...goEnv, GOCACHE: coldCache },
  });
  const warmRuns = [];
  for (let i = 0; i < 3; i++) {
    const warm = run("go", ["build", "./prototype/protocol-codegen/generated"], {
      env: { ...goEnv, GOCACHE: coldCache },
    });
    warmRuns.push(warm.elapsedMs);
  }
  const gofmt = run("gofmt", ["-l", resolve(GENERATED, "protocol_dto.go")]);
  if (gofmt.stdout.trim()) throw new Error(`generated Go is not gofmt clean: ${gofmt.stdout}`);

  return {
    typescript: {
      command: "tsc -p prototype/protocol-codegen/tsconfig.json --noEmit (strict)",
      runsMs: tsRuns,
      medianMs: median(tsRuns),
      clean: true,
    },
    go: {
      command: "go build ./prototype/protocol-codegen/generated",
      coldEmptyCacheMs: cold.elapsedMs,
      warmRunsMs: warmRuns,
      medianWarmMs: median(warmRuns),
      clean: true,
      gofmtClean: true,
    },
    artifacts: {
      typescript: artifactStats(artifacts.typescript),
      go: artifactStats(artifacts.go),
    },
  };
}

function sourceAlignmentCheck(contract) {
  const tsToSchema = {
    ServerInfoPayload: "ServerInfoStatusPayloadSchema",
    CreateBySpaceWorktreeRequest: "CreateBySpaceWorktreeRequestSchema",
    ProvidersSnapshotUpdatePayload: "ProvidersSnapshotUpdateMessageSchema",
    FirstAgentContext: "FirstAgentContextSchema",
    ChangeRequestCheckoutSource: "ChangeRequestCheckoutSourceSchema",
    ForgeChangeRequestAttachment: "ForgeChangeRequestAttachmentSchema",
    ForgeIssueAttachment: "ForgeIssueAttachmentSchema",
    TextAttachment: "TextAttachmentSchema",
    ExternalResourceAttachmentMetadata: "ExternalResourceAttachmentMetadataSchema",
    ReviewAttachment: "ReviewAttachmentSchema",
    ReviewAttachmentComment: "ReviewAttachmentCommentSchema",
    ReviewAttachmentContextLine: "ReviewAttachmentContextLineSchema",
    UploadedFileAttachment: "UploadedFileAttachmentSchema",
    ProviderSnapshotEntry: "ProviderSnapshotEntrySchema",
    CompactProviderSnapshotEntry: "CompactProviderSnapshotEntrySchema",
    CompactProviderSnapshotModel: "CompactProviderSnapshotModelSchema",
    CompactProviderSnapshot: "CompactProviderSnapshotSchema",
    AgentModelDefinition: "AgentModelDefinitionSchema",
    AgentSelectOption: "AgentSelectOptionSchema",
    AgentMode: "AgentModeSchema",
    ProviderSnapshotThinkingSet: "ProviderSnapshotThinkingSetSchema",
  };
  const documentedExceptions = [];
  const sm = sourceAlignmentCheck.schemaMap;
  const mismatches = [];
  let checkedTypes = 0;
  for (const [contractType, schemaName] of Object.entries(tsToSchema)) {
    checkedTypes++;
    const type = contract.types[contractType];
    const real = sm.get(schemaName);
    if (!real) {
      mismatches.push({
        type: contractType,
        schema: schemaName,
        problem: "schema not found by H1",
      });
      continue;
    }
    const realFields = [...real.fields].filter((name) => name !== "type").sort();
    const contractFields = type.fields
      .map((field) => field.name)
      .filter((name) => name !== "type")
      .sort();
    if (JSON.stringify(realFields) !== JSON.stringify(contractFields)) {
      mismatches.push({
        type: contractType,
        schema: schemaName,
        problem: "field set differs",
        contractFields,
        realFields,
      });
    }
    const realOptional = [...(real.optional ?? [])].filter((name) => name !== "type").sort();
    const contractOptional = type.fields
      .filter(
        (field) =>
          field.name !== "type" && (field.optional === true || field.default !== undefined),
      )
      .map((field) => field.name)
      .sort();
    if (JSON.stringify(realOptional) !== JSON.stringify(contractOptional)) {
      mismatches.push({
        type: contractType,
        schema: schemaName,
        problem: "optional set differs",
        contractOptional,
        realOptional,
      });
    }
    const realNullable = [...(real.nullable ?? [])].filter((name) => name !== "type").sort();
    const contractNullable = type.fields
      .filter((field) => field.name !== "type" && field.nullable === true)
      .map((field) => field.name)
      .sort();
    const exception = documentedExceptions.find((item) => item.type === contractType);
    const expectedContractNullable = exception
      ? contractNullable.filter((name) => !exception.fields.includes(name))
      : contractNullable;
    if (JSON.stringify(realNullable) !== JSON.stringify(expectedContractNullable)) {
      mismatches.push({
        type: contractType,
        schema: schemaName,
        problem: "nullable set differs",
        contractNullable,
        expectedContractNullable,
        realNullable,
      });
    }
    for (const enumField of real.enumFields ?? []) {
      const contractField = type.fields.find((field) => field.name === enumField.field);
      if (!contractField || contractField.type.kind !== "enum") {
        mismatches.push({
          type: contractType,
          schema: schemaName,
          problem: `enum field ${enumField.field} missing`,
        });
        continue;
      }
      const contractValues = [...contractField.type.values].sort();
      const realValues = [...enumField.values].sort();
      if (JSON.stringify(contractValues) !== JSON.stringify(realValues)) {
        mismatches.push({
          type: contractType,
          schema: schemaName,
          problem: `enum values differ for ${enumField.field}`,
          contractValues,
          realValues,
        });
      }
    }
  }
  return {
    checkedTypes,
    h1Parser: "scripts/protocol-source.mjs (analyzeProtocol().schemaMap())",
    passed: mismatches.length === 0,
    mismatches,
    documentedExceptions,
  };
}

function tsEquivalence(realModule, generatedModule, cases) {
  const results = {};
  for (const [message, cfg] of Object.entries(cases.messages)) {
    const zodSchema = realModule[cfg.zodSchema];
    const generatedSchema = generatedModule.prototypeSchemas[message];
    if (!zodSchema) throw new Error(`missing real schema ${cfg.zodSchema}`);
    if (!generatedSchema) throw new Error(`missing generated schema ${message}`);
    const caseResults = [];
    const mismatches = [];
    const corpusErrors = [];
    const structuralErrors = [];
    for (const c of cfg.cases) {
      const zodResult = zodSchema.safeParse(c.input);
      const generatedResult = generatedSchema.safeParse(c.input);
      const expectedKind = c.kind === "positive";
      if (zodResult.success !== expectedKind) {
        corpusErrors.push({ id: c.id, expectedKind, actual: zodResult.success });
      }
      const expectedStructural = c.structural !== "reject";
      if (generatedResult.success !== expectedStructural) {
        structuralErrors.push({
          id: c.id,
          expectedStructural,
          actual: generatedResult.success,
          issues: generatedResult.success ? undefined : generatedResult.error.issues,
        });
      }
      const zodPaths = zodResult.success
        ? []
        : zodResult.error.issues.map((issue) => issue.path).map((p) => p.join("."));
      const generatedPaths = generatedResult.success
        ? []
        : generatedResult.error.issues.map((issue) => issue.path).map((p) => p.join("."));
      const acceptanceAgreement = zodResult.success === generatedResult.success;
      const outputEqual =
        zodResult.success &&
        generatedResult.success &&
        canonicalJson(zodResult.data) === canonicalJson(generatedResult.data);
      const errorPathsEqual =
        !zodResult.success &&
        !generatedResult.success &&
        canonicalJson([...zodPaths].sort()) === canonicalJson([...generatedPaths].sort());
      const equivalent =
        acceptanceAgreement && (zodResult.success ? outputEqual === true : errorPathsEqual);
      let directErrorPathMatch;
      if (c.errorSchema && Array.isArray(c.input?.attachments) && !generatedResult.success) {
        const directSchema = realModule[c.errorSchema];
        const firstAttachmentIssue = generatedResult.error.issues.find(
          (issue) => issue.path[0] === "attachments" && typeof issue.path[1] === "number",
        );
        if (directSchema && firstAttachmentIssue) {
          const index = firstAttachmentIssue.path[1];
          const directResult = directSchema.safeParse(c.input.attachments[index]);
          const expectedPath = directResult.success
            ? []
            : ["attachments", index, ...directResult.error.issues[0].path].join(".");
          directErrorPathMatch = generatedPaths.includes(expectedPath);
        }
      }
      const result = {
        id: c.id,
        kind: c.kind,
        structural: c.structural ?? c.kind,
        tags: c.tags ?? [],
        zodAccepted: zodResult.success,
        generatedAccepted: generatedResult.success,
        equivalent,
        acceptanceAgreement,
        outputEqual: zodResult.success && generatedResult.success ? outputEqual : undefined,
        errorPathsEqual:
          !zodResult.success && !generatedResult.success ? errorPathsEqual : undefined,
        zodPaths,
        generatedPaths,
        directErrorPathMatch,
      };
      if (!equivalent) {
        const changedPaths =
          zodResult.success && generatedResult.success
            ? diffJsonPaths(zodResult.data, generatedResult.data)
            : [];
        mismatches.push({
          ...result,
          tags: c.tags ?? [],
          note: c.note,
          changedPaths,
          zodOutput: zodResult.success ? zodResult.data : undefined,
          generatedOutput: generatedResult.success ? generatedResult.data : undefined,
          generatedIssues: generatedResult.success ? undefined : generatedResult.error.issues,
        });
      }
      caseResults.push(result);
    }
    if (corpusErrors.length > 0)
      throw new Error(
        `${message}: corpus kind disagrees with real schema: ${JSON.stringify(corpusErrors)}`,
      );
    if (structuralErrors.length > 0)
      throw new Error(
        `${message}: generated validator violates structural expectation: ${JSON.stringify(structuralErrors)}`,
      );
    const total = caseResults.length;
    const equivalent = caseResults.filter((r) => r.equivalent).length;
    const mutualAccepted = caseResults.filter((r) => r.zodAccepted && r.generatedAccepted);
    const mutualRejected = caseResults.filter((r) => !r.zodAccepted && !r.generatedAccepted);
    const pureCases = caseResults.filter((r) => !r.tags.some((tag) => tag.startsWith("impure:")));
    results[message] = {
      zodSchema: cfg.zodSchema,
      total,
      equivalent,
      equivalenceRate: total === 0 ? 1 : equivalent / total,
      acceptanceAgreement: caseResults.filter((r) => r.acceptanceAgreement).length,
      outputAgreementOnMutualAccept: mutualAccepted.filter((r) => r.outputEqual).length,
      mutualAccepted: mutualAccepted.length,
      errorPathAgreementOnMutualReject: mutualRejected.filter((r) => r.errorPathsEqual).length,
      mutualRejected: mutualRejected.length,
      structuralExpectationPassed: structuralErrors.length === 0,
      pureCases: pureCases.length,
      pureCasesEquivalent: pureCases.filter((r) => r.equivalent).length,
      mismatches,
      cases: caseResults,
    };
  }
  return results;
}

function goEquivalence(goReport, realModule, cases) {
  const byMessage = new Map(
    goReport.messages.map((entry) => [
      entry.message,
      new Map(entry.results.map((result) => [result.id, result])),
    ]),
  );
  const out = {};
  for (const [message, cfg] of Object.entries(cases.messages)) {
    const zodSchema = realModule[cfg.zodSchema];
    const results = byMessage.get(message) ?? new Map();
    const casesOut = [];
    for (const c of cfg.cases) {
      const zodResult = zodSchema.safeParse(c.input);
      const goResult = results.get(c.id);
      if (!goResult) throw new Error(`Go harness missing case ${message}/${c.id}`);
      const goOutput = goResult.decoded ? goResult.output : undefined;
      const outputEqual =
        goResult.decoded &&
        zodResult.success &&
        canonicalJson(goOutput) === canonicalJson(zodResult.data);
      const acceptanceAgreement = goResult.decoded === zodResult.success;
      casesOut.push({
        id: c.id,
        kind: c.kind,
        tags: c.tags ?? [],
        zodAccepted: zodResult.success,
        goDecoded: goResult.decoded,
        acceptanceAgreement,
        outputEqual: goResult.decoded && zodResult.success ? outputEqual : undefined,
        goError: goResult.error,
        changedPaths:
          goResult.decoded && zodResult.success && !outputEqual
            ? diffJsonPaths(zodResult.data, goOutput)
            : [],
      });
    }
    const mutualAccepted = casesOut.filter((r) => r.zodAccepted && r.goDecoded);
    const decodeMismatches = casesOut.filter((r) => !r.acceptanceAgreement);
    out[message] = {
      goType: cfg.goType,
      total: casesOut.length,
      acceptanceAgreement: casesOut.filter((r) => r.acceptanceAgreement).length,
      decodeMismatches,
      outputAgreementOnMutualAccept: mutualAccepted.filter((r) => r.outputEqual).length,
      mutualAccepted: mutualAccepted.length,
      outputMismatches: mutualAccepted
        .filter((r) => !r.outputEqual)
        .map((r) => ({ id: r.id, tags: r.tags, changedPaths: r.changedPaths })),
      errorSamples: casesOut
        .filter((r) => r.goError)
        .slice(0, 8)
        .map((r) => ({ id: r.id, error: r.goError })),
      cases: casesOut,
    };
  }
  return out;
}

function markdownReport(report) {
  const lines = [];
  lines.push("# Issue #403 H2 protocol codegen prototype evidence");
  lines.push("");
  lines.push("> Prototype only, not production coverage.");
  lines.push("");
  lines.push(`- Base commit: \`${report.baseCommit}\``);
  lines.push(`- Contract SHA-256: \`${report.determinism.contract.sha256}\``);
  lines.push(`- Generated TS SHA-256: \`${report.compile.artifacts.typescript.sha256}\``);
  lines.push(`- Generated Go SHA-256: \`${report.compile.artifacts.go.sha256}\``);
  lines.push("");
  lines.push("## Verdict");
  lines.push("");
  lines.push(
    `- Full equivalence to current contracts: **${report.verdict.fullEquivalence ? "yes" : "no"}**`,
  );
  lines.push(
    `- Pure structural cases: **${report.verdict.pureStructural.equivalent}/${report.verdict.pureStructural.total}** equivalent`,
  );
  lines.push(
    `- All corpus cases: **${report.verdict.allCases.equivalent}/${report.verdict.allCases.total}** equivalent`,
  );
  lines.push("");
  lines.push(
    "| Message | Equiv | Acceptance | Output (both accept) | Error paths (both reject) | Pure cases |",
  );
  lines.push("| --- | --- | --- | --- | --- | --- |");
  for (const [message, summary] of Object.entries(report.tsEquivalence.messages)) {
    lines.push(
      `| ${message} | ${summary.equivalent}/${summary.total} | ${summary.acceptanceAgreement}/${summary.total} | ${summary.outputAgreementOnMutualAccept}/${summary.mutualAccepted} | ${summary.errorPathAgreementOnMutualReject}/${summary.mutualRejected} | ${summary.pureCasesEquivalent}/${summary.pureCases} |`,
    );
  }
  lines.push("");
  lines.push("## Determinism, compile, size");
  lines.push("");
  lines.push(
    `- Generation identical across ${report.determinism.runs} runs: **${report.determinism.identical}**`,
  );
  lines.push(
    `- Generation median: ${report.determinism.medianGenerationMs} ms (runs: ${report.determinism.generationMs.join(", ")} ms)`,
  );
  lines.push(
    `- TypeScript compile median: ${report.compile.typescript.medianMs} ms (runs: ${report.compile.typescript.runsMs.join(", ")} ms)`,
  );
  lines.push(
    `- Go compile cold/warm: ${report.compile.go.coldEmptyCacheMs} ms / ${report.compile.go.medianWarmMs} ms median warm`,
  );
  lines.push(
    `- Artifact size: TS ${report.compile.artifacts.typescript.bytes} B (${report.compile.artifacts.typescript.lines} lines, gzip ${report.compile.artifacts.typescript.gzipBytes} B); Go ${report.compile.artifacts.go.bytes} B (${report.compile.artifacts.go.lines} lines, gzip ${report.compile.artifacts.go.gzipBytes} B)`,
  );
  lines.push("");
  lines.push("## TypeScript mismatches vs current Zod schemas");
  lines.push("");
  for (const [message, summary] of Object.entries(report.tsEquivalence.messages)) {
    if (summary.mismatches.length === 0) continue;
    lines.push(`### ${message}`);
    lines.push("");
    for (const mismatch of summary.mismatches) {
      const reason =
        mismatch.zodAccepted !== mismatch.generatedAccepted
          ? `acceptance: zod=${mismatch.zodAccepted}, generated=${mismatch.generatedAccepted}`
          : `output differs at ${mismatch.changedPaths.map((p) => p.join(".")).join(", ")}`;
      lines.push(`- \`${mismatch.id}\`: ${reason} [${mismatch.tags.join(", ")}]`);
    }
    lines.push("");
  }
  lines.push("## Go DTO behavior");
  lines.push("");
  for (const [message, summary] of Object.entries(report.goDto.messages)) {
    lines.push(
      `- \`${message}\`: decode acceptance ${summary.acceptanceAgreement}/${summary.total}; output equal on mutual accept ${summary.outputAgreementOnMutualAccept}/${summary.mutualAccepted}; decode mismatches: ${summary.decodeMismatches.map((m) => m.id).join(", ") || "none"}`,
    );
  }
  lines.push("");
  lines.push("## Uncovered / not production coverage");
  lines.push("");
  for (const item of report.uncovered) lines.push(`- ${item}`);
  lines.push("");
  lines.push("## Production integration recommendations");
  lines.push("");
  for (const item of report.productionIntegration) lines.push(`- ${item}`);
  lines.push("");
  return lines.join("\n");
}

async function main() {
  rmSync(SCRATCH, { recursive: true, force: true });
  mkdirSync(SCRATCH, { recursive: true });
  const contractPath = resolve(HERE, "contract.json");
  const contract = loadContract(contractPath);
  const cases = JSON.parse(readFileSync(CASES_PATH, "utf8"));

  const determinism = measureDeterminism(contractPath);
  const known = generateArtifacts(contract);
  if (known.typescript !== determinism.snapshots.ts || known.go !== determinism.snapshots.go) {
    throw new Error("in-process generation differs from CLI generation");
  }
  const snapshotChange = writeArtifactSnapshot(determinism.snapshots);
  const compile = measureCompile({
    typescript: determinism.snapshots.ts,
    go: determinism.snapshots.go,
  });

  // Source-alignment check against H1's real declaration resolver.
  const protocolSource = await import(
    pathToFileURL(resolve(ROOT, "scripts/protocol-source.mjs")).href
  );
  sourceAlignmentCheck.schemaMap = protocolSource.analyzeProtocol(ROOT).schemaMap();
  const sourceAlignment = sourceAlignmentCheck(contract);
  if (!sourceAlignment.passed) {
    throw new Error(
      `contract disagrees with H1 real declarations: ${JSON.stringify(sourceAlignment.mismatches)}`,
    );
  }

  const jiti = createJiti(import.meta.url, { moduleCache: false });
  const realModule = {
    ...(await jiti.import(resolve(ROOT, "web/src/protocol/messages.ts"))),
    ...(await jiti.import(resolve(ROOT, "web/src/protocol/server-info.ts"))),
    ...(await jiti.import(resolve(ROOT, "web/src/protocol/daemon-permissions.ts"))),
  };
  const generatedModule = await jiti.import(resolve(GENERATED, "protocol_validator.gen.ts"));
  const tsResults = tsEquivalence(realModule, generatedModule, cases);

  const goEnv = { ...process.env, GOCACHE: join(SCRATCH, "gocache-cold") };
  const goRun = run(
    "go",
    ["run", "./prototype/protocol-codegen/harness", "prototype/protocol-codegen/cases.json"],
    { env: goEnv },
  );
  const goReport = JSON.parse(goRun.stdout);
  const goResults = goEquivalence(goReport, realModule, cases);

  // Daemon permission enum is from a const array, not a schemaMap declaration; verify against runtime.
  const daemonPermissions = realModule.DAEMON_PERMISSIONS;
  if (
    !Array.isArray(daemonPermissions) ||
    canonicalJson(daemonPermissions) !== canonicalJson(contract.types.DaemonPermission.values)
  ) {
    throw new Error("contract DaemonPermission values disagree with runtime DAEMON_PERMISSIONS");
  }

  const messageSummaries = Object.entries(tsResults).map(([message, summary]) => ({
    message,
    equivalent: summary.equivalent,
    total: summary.total,
  }));
  const pureTotals = messageSummaries.reduce(
    (acc, item) => {
      acc.total += tsResults[item.message].pureCases;
      acc.equivalent += tsResults[item.message].pureCasesEquivalent;
      return acc;
    },
    { total: 0, equivalent: 0 },
  );
  const allTotals = messageSummaries.reduce(
    (acc, item) => {
      acc.total += item.total;
      acc.equivalent += item.equivalent;
      return acc;
    },
    { total: 0, equivalent: 0 },
  );
  const mismatches = Object.entries(tsResults).flatMap(([message, summary]) =>
    summary.mismatches
      .filter((m) => !m.tags.some((tag) => tag.startsWith("impure:")))
      .map((m) => ({ message, id: m.id })),
  );
  if (mismatches.length > 0) {
    throw new Error(
      `pure structural cases diverged from current schemas: ${JSON.stringify(mismatches)}`,
    );
  }

  const allMessagesEquivalent = Object.values(tsResults).every((s) => s.equivalent === s.total);
  const report = {
    issue: 403,
    prototype: "prototype/protocol-codegen",
    baseCommit: "168d8b1e1cbe1a7e5bb2c3feea97d0724ac670d1",
    contractPath: "prototype/protocol-codegen/contract.json",
    generatedFiles: {
      typescript: "prototype/protocol-codegen/generated/protocol_validator.gen.ts",
      go: "prototype/protocol-codegen/generated/protocol_dto.go",
    },
    determinism: { ...determinism.report, contract: determinism.contract },
    snapshotChangedDuringRun: snapshotChange,
    compile,
    sourceAlignment,
    tsEquivalence: { messages: tsResults },
    goDto: {
      command: "go run ./prototype/protocol-codegen/harness prototype/protocol-codegen/cases.json",
      runMs: goRun.elapsedMs,
      messages: goResults,
    },
    verdict: {
      question:
        "Can one pure structural contract generate a compilable Go DTO and a TypeScript validator equivalent to the current real contracts for server_info, workspace.worktree.create.request, and providers_snapshot_update?",
      fullEquivalence: allMessagesEquivalent,
      pureStructural: pureTotals,
      allCases: allTotals,
      byMessage: Object.fromEntries(
        Object.entries(tsResults).map(([message, summary]) => [
          message,
          {
            equivalent: summary.equivalent === summary.total,
            equivalentCases: summary.equivalent,
            totalCases: summary.total,
            pureCasesEquivalent: summary.pureCasesEquivalent,
            pureCases: summary.pureCases,
            blockers: summary.mismatches.map((m) => ({ id: m.id, tags: m.tags })),
          },
        ]),
      ),
    },
    uncovered: [
      "This prototype covers only three messages and does not establish parity for other protocol domains, daemon/WebSocket integration, persistence, or production CI wiring.",
      "Go DTOs alone are not validators: encoding/json accepts missing required fields, invalid enum values, out-of-range numbers, and drops unknown keys; error messages name Go struct fields rather than wire JSON paths. server_info passthrough unknown keys cannot be preserved by a plain struct. Defaults (enabled/forge) and trim normalization are not applied. A generated Go decoder/validator or custom unmarshal layer is required for acceptance/rejection and diagnostic parity.",
      "Go union flattening for AgentAttachment is lossy by design: it merges variant fields into one struct and cannot enforce per-variant required fields or preserve variant-specific semantics without a custom UnmarshalJSON/validator.",
      "The shipped zod-aot WSOutboundMessageSchema validates status payloads through StatusMessageSchema (status:z.string().passthrough()); server_info payload validation happens separately in parseServerInfoStatusPayload. This prototype compares against ServerInfoStatusPayloadSchema, not the shipped zod-aot wrapper, and does not use or patch zod-aot.",
      "No runtime performance benchmark (beyond compile and artifact size) was run; no daemon, credentials, node_modules edits, PR, push, or mainline changes were made.",
    ],
    productionIntegration: [
      "Keep one language-neutral contract module as the single source. Generate deterministic Go DTOs plus strict Go decode/validation and TypeScript validators into checked-in or CI-verified artifacts, with golden regeneration/hash checks.",
      "For Go, generate required-field presence tracking, enum/literal/range checks, unknown-key policy (strip/passthrough/strict), and JSON paths in errors. Generate union-aware unmarshal for discriminated unions instead of flattening.",
      "Keep generated generators self-contained. Do not patch zod-aot or write node_modules. Compare generation against committed hashes in CI and measure compile time and artifact size per domain.",
      "Retire existing manual parity checks domain-by-domain (H6a/H6b) only after generated validators detect the same mismatches on the real corpus and negative fixtures the current audit covers.",
    ],
  };

  mkdirSync(EVIDENCE, { recursive: true });
  writeFileSync(join(EVIDENCE, "report.json"), JSON.stringify(report, null, 2) + "\n");
  writeFileSync(join(EVIDENCE, "report.md"), markdownReport(report));
  console.info(
    `verdict: full equivalence=${report.verdict.fullEquivalence}; pure structural ${pureTotals.equivalent}/${pureTotals.total}; all corpus ${allTotals.equivalent}/${allTotals.total}`,
  );
  for (const [message, summary] of Object.entries(tsResults)) {
    console.info(
      `  ${message}: ${summary.equivalent}/${summary.total} (pure ${summary.pureCasesEquivalent}/${summary.pureCases}, acceptance ${summary.acceptanceAgreement}/${summary.total}, output ${summary.outputAgreementOnMutualAccept}/${summary.mutualAccepted}, errors ${summary.errorPathAgreementOnMutualReject}/${summary.mutualRejected})`,
    );
  }
  console.info(
    `artifacts: TS ${report.compile.artifacts.typescript.bytes} B / Go ${report.compile.artifacts.go.bytes} B; tsc median ${report.compile.typescript.medianMs} ms; go cold ${report.compile.go.coldEmptyCacheMs} ms / warm median ${report.compile.go.medianWarmMs} ms; deterministic=${report.determinism.identical}`,
  );
  if (snapshotChange.tsChanged || snapshotChange.goChanged) {
    console.info("generated snapshot changed; review and commit generated/");
  }
}

await main();
