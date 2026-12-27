#!/usr/bin/env node
import { mkdirSync, readFileSync, writeFileSync, existsSync, readdirSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { analyzeProtocol } from "./protocol-source.mjs";
import { extractProtocolContracts } from "./protocol-codegen/contract.mjs";
import {
  generateDomainTypeScript,
  generateGo,
  generateGoContract,
  generateGoSupport,
  generateSharedTypeScript,
  validateContract,
} from "./protocol-codegen/emit.mjs";

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");

function makeDomain(id, source) {
  return {
    id,
    source,
    goPackage: "protocoldto",
    outputs: {
      typescript: `web/src/protocol/generated/domains/${id}.gen.ts`,
      go: `internal/protocol/protocoldto/${id.replaceAll("-", "_")}.gen.go`,
    },
  };
}

export const PROTOCOL_DOMAINS = [
  ["access", "web/src/protocol/domains/access.ts"],
  ["agent-messages", "web/src/protocol/domains/agent-messages.ts"],
  ["agent-payloads", "web/src/protocol/domains/agent-payloads.ts"],
  ["checkout-messages", "web/src/protocol/domains/checkout-messages.ts"],
  ["chief-messages", "web/src/protocol/domains/chief-messages.ts"],
  ["daemon-config", "web/src/protocol/domains/daemon-config.ts"],
  ["daemon-messages", "web/src/protocol/domains/daemon-messages.ts"],
  ["file-messages", "web/src/protocol/domains/file-messages.ts"],
  ["hosts-messages", "web/src/protocol/domains/hosts-messages.ts"],
  ["mcp-server", "web/src/protocol/domains/mcp-server.ts"],
  ["provider-messages", "web/src/protocol/domains/provider-messages.ts"],
  ["terminal-messages", "web/src/protocol/domains/terminal-messages.ts"],
  ["workspace-messages", "web/src/protocol/domains/workspace-messages.ts"],
  ["tunnels", "web/src/protocol/tunnels.ts"],
  ["schedule-rpc", "web/src/protocol/schedule/rpc-schemas.ts"],
  ["mcp-hub-rpc", "web/src/protocol/mcp-hub/rpc-schemas.ts"],
].map(([id, source]) => makeDomain(id, source));

// Messages whose canonical Zod schema uses non-structural behavior (for example custom
// `.refine()` predicates) cannot be represented by the structural contract generator without
// writing a second handwritten contract. They are listed explicitly so generation fails loudly
// on every other unsupported shape and so stale entries are caught when the schema changes.
export const UNSUPPORTED_PROTOCOL_MESSAGES = new Map([
  // project.config.{read,write}.{request,response} carry BySpaceConfigRaw, whose
  // BySpaceServicePortAllocationSchema uses custom `.refine()` predicates (range exists and is an
  // inclusive 1-65535 port range). Those predicates are not structural and would need a second
  // handwritten contract; these three messages stay on the canonical Zod/zod-aot path.
  ["project.config.write.request", "unsupported schema modifier(s): refine"],
  ["project.config.read.response", "unsupported schema modifier(s): refine"],
  ["project.config.write.response", "unsupported schema modifier(s): refine"],
]);

const GO_SUPPORT_PATH = "internal/protocol/protocoldto/nullable.gen.go";
const GO_CONTRACT_PATH = "internal/protocol/protocoldto/contract.gen.go";
const INDEX_TS_PATH = "web/src/protocol/generated/domains/index.gen.ts";
const SHARED_TS_PATH = "web/src/protocol/generated/domains/shared.gen.ts";

export function collectProtocolDomainMessages(program) {
  const domainBySource = new Map(PROTOCOL_DOMAINS.map((domain) => [domain.source, domain]));
  const messages = [];
  const byMessage = new Map();
  const bySource = new Map();
  for (const [unionName, direction] of [
    ["SessionOutboundMessageSchema", "outbound"],
    ["SessionInboundMessageSchema", "inbound"],
  ]) {
    const infos = program.unionSchemaMap(unionName);
    const entries = program.unionMemberEntries(unionName);
    for (const entry of entries) {
      if (!entry.target) {
        throw new Error(`${entry.schemaName}: union member did not resolve to a declaration`);
      }
      const info = infos.get(entry.schemaName);
      if (!info) throw new Error(`${entry.schemaName}: union member metadata is missing`);
      const key = info.key;
      if (!key) throw new Error(`${entry.schemaName}: message has no literal type discriminator`);
      const schemaName = entry.target.name;
      const source = info.file;
      const domain = domainBySource.get(source);
      if (!domain) {
        throw new Error(
          `message ${key} (${schemaName}) is declared in ${source}; add that source file to PROTOCOL_DOMAINS`,
        );
      }
      const existing = byMessage.get(key);
      if (existing) {
        if (existing.schemaName !== schemaName || existing.source !== source) {
          throw new Error(
            `message ${key} maps to both ${existing.source}#${existing.schemaName} and ${source}#${schemaName}`,
          );
        }
        if (!existing.directions.includes(direction)) existing.directions.push(direction);
        continue;
      }
      const message = {
        message: key,
        schemaName,
        source,
        domainId: domain.id,
        directions: [direction],
      };
      byMessage.set(key, message);
      messages.push(message);
      if (!bySource.has(source)) bySource.set(source, []);
      bySource.get(source).push(message);
    }
  }
  return { messages, bySource };
}

function stable(value) {
  if (Array.isArray(value)) return value.map(stable);
  if (value && typeof value === "object") {
    const sortedKeys = Object.keys(value).sort();
    const entries = sortedKeys.map((key) => [key, stable(value[key])]);
    return Object.fromEntries(entries);
  }
  return value;
}

function buildDomainContracts(program) {
  const { messages, bySource } = collectProtocolDomainMessages(program);
  const byKey = new Map(messages.map((message) => [message.message, message]));
  for (const key of UNSUPPORTED_PROTOCOL_MESSAGES.keys()) {
    if (!byKey.has(key)) {
      throw new Error(
        `UNSUPPORTED_PROTOCOL_MESSAGES entry ${key} is stale: message no longer exists`,
      );
    }
  }
  const results = [];
  for (const domain of PROTOCOL_DOMAINS) {
    const domainMessages = bySource.get(domain.source) ?? [];
    const supported = [];
    for (const message of domainMessages) {
      if (UNSUPPORTED_PROTOCOL_MESSAGES.has(message.message)) continue;
      supported.push(message);
    }
    if (supported.length === 0) continue;
    let contract;
    try {
      contract = extractProtocolContracts(program, {
        messages: supported.map(({ message, schemaName }) => ({ message, schemaName })),
      });
    } catch (error) {
      throw new Error(
        `failed to extract protocol domain ${domain.id} (${domain.source}): ${
          error instanceof Error ? error.message : String(error)
        }`,
        { cause: error },
      );
    }
    validateContract(contract);
    results.push({
      domain,
      contract,
      messages: domainMessages,
      supported,
      skipped: domainMessages.filter((message) =>
        UNSUPPORTED_PROTOCOL_MESSAGES.has(message.message),
      ),
    });
  }
  for (const [key, reason] of UNSUPPORTED_PROTOCOL_MESSAGES.entries()) {
    const message = byKey.get(key);
    try {
      extractProtocolContracts(program, {
        messages: [{ message: key, schemaName: message.schemaName }],
      });
    } catch (error) {
      if (!String(error instanceof Error ? error.message : error).includes(reason)) {
        throw new Error(
          `UNSUPPORTED_PROTOCOL_MESSAGES entry ${key} reason is stale; expected failure containing ${JSON.stringify(reason)}, got: ${
            error instanceof Error ? error.message : String(error)
          }`,
          { cause: error },
        );
      }
      continue;
    }
    throw new Error(
      `UNSUPPORTED_PROTOCOL_MESSAGES entry ${key} is stale: schema now generates successfully`,
    );
  }
  return { results, messages };
}

function domainSchemaVar(domainId) {
  return `${domainId.replaceAll("-", "_")}Schemas`;
}

function generateIndexTypeScript(domains, messages) {
  const byKey = new Map(messages.map((message) => [message.message, message]));
  const domainIds = new Map(domains.map((domain) => [domain.id, domain]));
  const lines = [];
  lines.push("// AUTO-GENERATED by scripts/generate-protocol-domain.mjs. DO NOT EDIT.");
  lines.push(
    "// The canonical Zod schemas remain the authoring source; this file is derived output.",
  );
  lines.push("");
  for (const domain of domains) {
    lines.push(
      `import { protocolSchemas as ${domainSchemaVar(domain.id)} } from "./${domain.id}.gen";`,
    );
  }
  const generatedMessages = [];
  for (const domain of domains) {
    const domainMessages = messages.filter(
      (message) =>
        message.domainId === domain.id && !UNSUPPORTED_PROTOCOL_MESSAGES.has(message.message),
    );
    for (const message of domainMessages) {
      if (byKey.get(message.message)?.directions.length) generatedMessages.push(message);
    }
  }
  function emitRegistry(name, directions) {
    lines.push(`export const ${name} = {`);
    for (const message of generatedMessages) {
      if (!message.directions.some((direction) => directions.includes(direction))) continue;
      const domain = domainIds.get(message.domainId);
      const schema = `${domainSchemaVar(domain.id)}[${JSON.stringify(message.message)}]`;
      lines.push(`  ${JSON.stringify(message.message)}: ${schema},`);
    }
    lines.push("} as const;");
    lines.push("");
  }
  emitRegistry("generatedInboundProtocolSchemas", ["inbound"]);
  emitRegistry("generatedOutboundProtocolSchemas", ["outbound"]);
  lines.push("export const generatedProtocolSchemas = {");
  lines.push("  ...generatedInboundProtocolSchemas,");
  lines.push("  ...generatedOutboundProtocolSchemas,");
  lines.push("} as const;");
  lines.push("");
  lines.push("export type GeneratedProtocolMessageType = keyof typeof generatedProtocolSchemas;");
  lines.push(
    "export type GeneratedInboundProtocolMessageType = keyof typeof generatedInboundProtocolSchemas;",
  );
  lines.push(
    "export type GeneratedOutboundProtocolMessageType = keyof typeof generatedOutboundProtocolSchemas;",
  );
  lines.push("");
  return lines.join("\n");
}

export function renderProtocolDomainArtifacts(root = ROOT) {
  const program = analyzeProtocol(root);
  const { results, messages } = buildDomainContracts(program);
  const files = new Map();
  const mergedTypes = new Map();
  const typeDomains = new Map();
  for (const { domain, contract } of results) {
    for (const [name, type] of Object.entries(contract.types)) {
      if (mergedTypes.has(name)) {
        const previous = mergedTypes.get(name);
        if (JSON.stringify(stable(previous)) !== JSON.stringify(stable(type))) {
          throw new Error(
            `Protocol type collision: ${name} differs between generated domains (${domain.id})`,
          );
        }
      } else {
        mergedTypes.set(name, type);
      }
      if (!typeDomains.has(name)) typeDomains.set(name, new Set());
      typeDomains.get(name).add(domain.id);
    }
  }
  const sharedTypeNames = new Set(
    [...typeDomains.entries()].filter(([, domains]) => domains.size > 1).map(([name]) => name),
  );
  const sharedTypes = Object.fromEntries(
    [...mergedTypes.entries()].filter(([name]) => sharedTypeNames.has(name)),
  );
  files.set(
    SHARED_TS_PATH,
    generateSharedTypeScript(sharedTypes, { source: "web/src/protocol/domains" }),
  );
  for (const { domain, contract } of results) {
    files.set(
      domain.outputs.typescript,
      generateDomainTypeScript(contract, { source: domain.source }, sharedTypeNames),
    );
    const ownedTypes = new Set(Object.keys(contract.types).filter((name) => mergedTypes.has(name)));
    for (const name of Object.keys(contract.types)) {
      const owners = [...typeDomains.get(name)];
      if (owners[0] !== domain.id) ownedTypes.delete(name);
    }
    files.set(
      domain.outputs.go,
      generateGo(contract, domain.goPackage, { source: domain.source }, { onlyTypes: ownedTypes }),
    );
  }
  const packageName = PROTOCOL_DOMAINS[0].goPackage;
  const mergedMessages = Object.fromEntries(
    results.flatMap(({ contract }) => Object.entries(contract.messages)),
  );
  files.set(
    GO_CONTRACT_PATH,
    generateGoContract(
      { contractVersion: 1, types: Object.fromEntries(mergedTypes), messages: mergedMessages },
      packageName,
      { source: "web/src/protocol/domains" },
    ),
  );
  files.set(GO_SUPPORT_PATH, generateGoSupport(packageName, { source: "web/src/protocol" }));
  files.set(
    INDEX_TS_PATH,
    generateIndexTypeScript(
      results.map((result) => result.domain),
      messages,
    ),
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
  const generatedDomainsDir = resolve(root, "web/src/protocol/generated/domains");
  if (existsSync(generatedDomainsDir)) {
    for (const entry of readdirSync(generatedDomainsDir)) {
      if (!entry.endsWith(".gen.ts")) continue;
      const relativePath = `web/src/protocol/generated/domains/${entry}`;
      if (!files.has(relativePath)) mismatches.push(`${relativePath} (stale)`);
    }
  }
  const goDtoDir = resolve(root, "internal/protocol/protocoldto");
  if (existsSync(goDtoDir)) {
    for (const entry of readdirSync(goDtoDir)) {
      if (!entry.endsWith(".gen.go")) continue;
      const relativePath = `internal/protocol/protocoldto/${entry}`;
      if (!files.has(relativePath)) mismatches.push(`${relativePath} (stale)`);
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
