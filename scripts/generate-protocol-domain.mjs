#!/usr/bin/env node
import { mkdirSync, readFileSync, writeFileSync, existsSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { analyzeProtocol } from "./protocol-source.mjs";
import { extractDomainContract } from "./protocol-codegen/contract.mjs";
import {
  generateGo,
  generateGoSupport,
  generateTypeScript,
  validateContract,
} from "./protocol-codegen/emit.mjs";

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");

export const PROTOCOL_DOMAINS = [
  {
    id: "workspace-worktree-create",
    message: "workspace.worktree.create.request",
    schemaName: "CreateBySpaceWorktreeRequestSchema",
    source: "web/src/protocol/domains/workspace-messages.ts",
    goPackage: "protocoldto",
    outputs: {
      typescript: "web/src/protocol/generated/domains/workspace-worktree-create.gen.ts",
      go: "internal/protocol/protocoldto/workspace_worktree_create.gen.go",
    },
  },
];

const GO_SUPPORT_PATH = "internal/protocol/protocoldto/nullable.gen.go";

function domainArtifacts(root, domain, program) {
  const contract = extractDomainContract(program, domain);
  validateContract(contract);
  const metadata = { source: domain.source };
  return [
    {
      path: domain.outputs.typescript,
      content: generateTypeScript(contract, metadata),
    },
    {
      path: domain.outputs.go,
      content: generateGo(contract, domain.goPackage, metadata),
    },
  ];
}

export function renderProtocolDomainArtifacts(root = ROOT) {
  const program = analyzeProtocol(root);
  const files = new Map();
  for (const domain of PROTOCOL_DOMAINS) {
    for (const artifact of domainArtifacts(root, domain, program)) {
      files.set(artifact.path, artifact.content);
    }
  }
  const packageName = PROTOCOL_DOMAINS[0].goPackage;
  files.set(
    GO_SUPPORT_PATH,
    generateGoSupport(packageName, { source: PROTOCOL_DOMAINS[0].source }),
  );
  return files;
}

export function writeProtocolDomainArtifacts(root = ROOT) {
  const files = renderProtocolDomainArtifacts(root);
  for (const [relativePath, content] of files) {
    const absolutePath = resolve(root, relativePath);
    mkdirSync(dirname(absolutePath), { recursive: true });
    if (!existsSync(absolutePath) || readFileSync(absolutePath, "utf8") !== content) {
      writeFileSync(absolutePath, content);
    }
  }
  return [...files.keys()].sort();
}

export function checkProtocolDomainArtifacts(root = ROOT) {
  const files = renderProtocolDomainArtifacts(root);
  const mismatches = [];
  for (const [relativePath, content] of files) {
    const absolutePath = resolve(root, relativePath);
    if (!existsSync(absolutePath) || readFileSync(absolutePath, "utf8") !== content) {
      mismatches.push(relativePath);
    }
  }
  return mismatches.sort();
}

function parseArgs(argv) {
  const args = { check: false };
  for (const arg of argv) {
    if (arg === "--check") args.check = true;
    else throw new Error(`unknown argument ${arg}`);
  }
  return args;
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  try {
    const args = parseArgs(process.argv.slice(2));
    if (args.check) {
      const mismatches = checkProtocolDomainArtifacts(ROOT);
      if (mismatches.length > 0) {
        console.error(
          `Generated protocol artifacts are out of date:\n${mismatches.map((file) => `  ${file}`).join("\n")}\nRun npm run generate:protocol`,
        );
        process.exitCode = 1;
      } else {
        console.info("Generated protocol artifacts match their canonical Zod schemas.");
      }
    } else {
      const written = writeProtocolDomainArtifacts(ROOT);
      console.info(`Generated protocol artifacts: ${written.join(", ")}`);
    }
  } catch (error) {
    console.error(error instanceof Error ? error.message : String(error));
    process.exitCode = 1;
  }
}
