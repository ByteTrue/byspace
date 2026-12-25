#!/usr/bin/env node
/* eslint-disable complexity, max-depth -- Recursive contract parser/emitter; depth mirrors the contract. */
// Throwaway prototype generator for issue #403 (H2). One pure structural contract -> TS validator + Go DTO.
// This file intentionally has no dependency on zod-aot, parser patches, or node_modules writes.
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { spawnSync } from "node:child_process";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const HERE = dirname(fileURLToPath(import.meta.url));

export function loadContract(contractPath = resolve(HERE, "contract.json")) {
  const contract = JSON.parse(readFileSync(contractPath, "utf8"));
  validateContract(contract);
  return contract;
}

export function validateContract(contract) {
  if (contract.contractVersion !== 1) throw new Error("unsupported contractVersion");
  if (!contract.types || !contract.messages) throw new Error("contract needs types and messages");
  const names = new Set(Object.keys(contract.types));
  const checkType = (type, where) => {
    if (!type || typeof type !== "object") throw new Error(`${where}: missing type`);
    switch (type.kind) {
      case "string":
        if (
          type.minLength !== undefined &&
          (!Number.isInteger(type.minLength) || type.minLength < 0)
        )
          throw new Error(`${where}: minLength must be a non-negative integer`);
        if (type.pattern !== undefined && type.pattern !== "\\S")
          throw new Error(`${where}: unsupported string pattern`);
        return;
      case "number":
      case "boolean":
      case "unknown":
        return;
      case "literal":
        if (typeof type.value !== "string") throw new Error(`${where}: literal must be string`);
        return;
      case "enum":
        if (!Array.isArray(type.values) || type.values.length === 0)
          throw new Error(`${where}: enum needs values`);
        if (new Set(type.values).size !== type.values.length)
          throw new Error(`${where}: duplicate enum value`);
        return;
      case "array":
        checkType(type.items, `${where}[]`);
        return;
      case "record":
        checkType(type.values, `${where} record`);
        return;
      case "ref":
        if (!names.has(type.name)) throw new Error(`${where}: unknown ref ${type.name}`);
        return;
      case "object": {
        if (!Array.isArray(type.fields)) throw new Error(`${where}: object needs fields`);
        const seen = new Set();
        for (const field of type.fields) {
          if (!field.name || seen.has(field.name)) throw new Error(`${where}: duplicate field`);
          seen.add(field.name);
          checkType(field.type, `${where}.${field.name}`);
          if (field.default !== undefined) {
            const leaf = field.type.kind;
            if (!["string", "number", "boolean", "enum", "literal"].includes(leaf))
              throw new Error(
                `${where}.${field.name}: default is allowed on primitive leaves only`,
              );
          }
        }
        return;
      }
      case "discriminatedUnion": {
        const values = new Set();
        for (const variant of type.variants) {
          if (variant.kind !== "ref") throw new Error(`${where}: union variants must be refs`);
          const target = contract.types[variant.name];
          if (!target || target.kind !== "object")
            throw new Error(`${where}: union variant ${variant.name} must be an object`);
          const tag = target.fields.find((f) => f.name === type.discriminator);
          if (!tag || tag.type.kind !== "literal" || tag.optional || tag.nullable)
            throw new Error(
              `${where}: variant ${variant.name} lacks required literal discriminator`,
            );
          if (values.has(tag.type.value)) throw new Error(`${where}: duplicate discriminator`);
          values.add(tag.type.value);
        }
        return;
      }
      default:
        throw new Error(`${where}: unknown type kind ${type.kind}`);
    }
  };
  for (const [name, type] of Object.entries(contract.types)) checkType(type, name);
  for (const [message, ref] of Object.entries(contract.messages)) {
    const name = ref.$ref ?? ref.name;
    if (
      (ref.kind !== undefined && ref.kind !== "ref") ||
      typeof name !== "string" ||
      !names.has(name)
    )
      throw new Error(`message ${message}: must reference a type`);
  }
}

// ---------------------------------------------------------------------------------------------
// TypeScript validator
// ---------------------------------------------------------------------------------------------

function tsTypeOf(type, field) {
  let base;
  switch (type.kind) {
    case "string":
      base = "string";
      break;
    case "number":
      base = "number";
      break;
    case "boolean":
      base = "boolean";
      break;
    case "unknown":
      base = "unknown";
      break;
    case "literal":
      base = JSON.stringify(type.value);
      break;
    case "enum":
      base = type.values.map((v) => JSON.stringify(v)).join(" | ");
      break;
    case "array":
      base = `Array<${tsTypeOf(type.items, null)}>`;
      break;
    case "record":
      base = `Record<string, ${tsTypeOf(type.values, null)}>`;
      break;
    case "ref":
      base = type.name;
      break;
    case "discriminatedUnion":
      base = type.variants.map((v) => v.name).join(" | ");
      break;
    default:
      throw new Error(`unsupported TS type kind ${type.kind}`);
  }
  if (field?.nullable) base = `${base} | null`;
  return base;
}

function emitTsInterface(name, type, contract, lines) {
  if (type.kind === "enum") {
    lines.push(`export type ${name} = ${type.values.map((v) => JSON.stringify(v)).join(" | ")};`);
    return;
  }
  if (type.kind === "discriminatedUnion") {
    lines.push(`export type ${name} = ${type.variants.map((v) => v.name).join(" | ")};`);
    return;
  }
  if (type.kind !== "object") {
    lines.push(`export type ${name} = ${tsTypeOf(type, null)};`);
    return;
  }
  lines.push(`export interface ${name} {`);
  for (const field of type.fields) {
    const optional = field.optional && field.default === undefined ? "?" : "";
    lines.push(`  ${field.name}${optional}: ${tsTypeOf(field.type, field)};`);
  }
  lines.push("}");
}

function generateTypeScript(contract) {
  const lines = [];
  lines.push(
    "// AUTO-GENERATED prototype — issue #403 H2 protocol codegen experiment. DO NOT EDIT.",
  );
  lines.push("// Source: prototype/protocol-codegen/contract.json");
  lines.push(
    "/* eslint-disable complexity, max-depth, no-shadow -- Generated structural validator. */",
  );
  lines.push("");
  lines.push("export type __Path = Array<string | number>;");
  lines.push("export interface __Issue { path: __Path; code: string; message: string; }");
  lines.push(
    "export type ValidationResult<T> = { success: true; data: T } | { success: false; error: { issues: __Issue[] } };",
  );
  lines.push("");
  lines.push("export class ValidationError extends Error {");
  lines.push("  readonly issues: __Issue[];");
  lines.push("  constructor(issues: __Issue[]) {");
  lines.push(
    '    super(issues.map((issue) => `${issue.path.map(String).join(".")}: ${issue.message}`).join("; "));',
  );
  lines.push('    this.name = "ValidationError";');
  lines.push("    this.issues = issues;");
  lines.push("  }");
  lines.push("}");
  lines.push("");
  lines.push("function __isRecord(value: unknown): value is Record<string, unknown> {");
  lines.push('  return typeof value === "object" && value !== null && !Array.isArray(value);');
  lines.push("}");
  lines.push("");

  const enumVarBySignature = new Map();
  const enumDecls = [];
  const enumVarFor = (values) => {
    const sig = JSON.stringify(values);
    if (enumVarBySignature.has(sig)) return enumVarBySignature.get(sig);
    const name = `__enumValues_${enumDecls.length}`;
    enumDecls.push(`${name} = [${values.map((v) => JSON.stringify(v)).join(", ")}] as const;`);
    enumVarBySignature.set(sig, name);
    return name;
  };

  for (const [name, type] of Object.entries(contract.types)) {
    emitTsInterface(name, type, contract, lines);
    lines.push("");
  }
  for (const type of Object.values(contract.types)) {
    if (type.kind === "enum") enumVarFor(type.values);
  }

  // Emit statements that validate `valueExpr` and normalize it into `targetVar`.
  const emitNormalize = (type, valueExpr, targetVar, pathExpr, issuesVar, outLines, indent) => {
    const pad = " ".repeat(indent);
    const fail = (code, messageJson, at = pathExpr) =>
      `${pad}${issuesVar}.push({ path: ${at}, code: ${JSON.stringify(code)}, message: ${messageJson} });`;
    switch (type.kind) {
      case "unknown":
        outLines.push(`${pad}${targetVar} = ${valueExpr};`);
        return;
      case "string":
        outLines.push(`${pad}if (typeof ${valueExpr} !== "string") {`);
        outLines.push(fail("invalid_type", '"Expected string"'));
        const stringChecks = [];
        if (type.minLength !== undefined)
          stringChecks.push(`${valueExpr}.length < ${type.minLength}`);
        if (type.pattern === "\\S") stringChecks.push(`!new RegExp("\\\\S").test(${valueExpr})`);
        if (stringChecks.length > 0) {
          outLines.push(`${pad}} else if (${stringChecks.join(" || ")}) {`);
          const message =
            type.pattern === "\\S"
              ? "Expected a string containing a non-whitespace character"
              : `Expected at least ${type.minLength} character(s)`;
          outLines.push(fail("too_small", JSON.stringify(message)));
        }
        outLines.push(`${pad}} else {`);
        outLines.push(`${pad}  ${targetVar} = ${valueExpr};`);
        outLines.push(`${pad}}`);
        return;
      case "number":
        outLines.push(
          `${pad}if (typeof ${valueExpr} !== "number" || !Number.isFinite(${valueExpr})) {`,
        );
        outLines.push(fail("invalid_type", '"Expected finite number"'));
        outLines.push(`${pad}} else {`);
        if (type.integer) {
          outLines.push(`${pad}  if (!Number.isInteger(${valueExpr})) {`);
          outLines.push(fail("invalid_type", '"Expected integer"'));
          outLines.push(`${pad}  }`);
        }
        if (type.minimum !== undefined) {
          outLines.push(`${pad}  if (${valueExpr} < ${type.minimum}) {`);
          outLines.push(fail("too_small", JSON.stringify(`Expected number >= ${type.minimum}`)));
          outLines.push(`${pad}  }`);
        }
        outLines.push(
          `${pad}  if (${issuesVar}.length === __issueCount) ${targetVar} = ${valueExpr};`,
        );
        outLines.push(`${pad}}`);
        return;
      case "boolean":
        outLines.push(`${pad}if (typeof ${valueExpr} !== "boolean") {`);
        outLines.push(fail("invalid_type", '"Expected boolean"'));
        outLines.push(`${pad}} else {`);
        outLines.push(`${pad}  ${targetVar} = ${valueExpr};`);
        outLines.push(`${pad}}`);
        return;
      case "literal":
        outLines.push(`${pad}if (${valueExpr} !== ${JSON.stringify(type.value)}) {`);
        outLines.push(
          fail("invalid_value", JSON.stringify(`Expected ${JSON.stringify(type.value)}`)),
        );
        outLines.push(`${pad}} else {`);
        outLines.push(`${pad}  ${targetVar} = ${valueExpr};`);
        outLines.push(`${pad}}`);
        return;
      case "enum": {
        const arr = enumVarFor(type.values);
        outLines.push(
          `${pad}if (typeof ${valueExpr} !== "string" || !${arr}.includes(${valueExpr} as never)) {`,
        );
        outLines.push(
          fail(
            "invalid_value",
            JSON.stringify(
              `Expected one of ${type.values.map((v) => JSON.stringify(v)).join(" | ")}`,
            ),
          ),
        );
        outLines.push(`${pad}} else {`);
        outLines.push(`${pad}  ${targetVar} = ${valueExpr};`);
        outLines.push(`${pad}}`);
        return;
      }
      case "array":
        outLines.push(`${pad}if (!Array.isArray(${valueExpr})) {`);
        outLines.push(fail("invalid_type", '"Expected array"'));
        outLines.push(`${pad}} else {`);
        outLines.push(`${pad}  const __list: unknown[] = [];`);
        outLines.push(`${pad}  for (let i = 0; i < ${valueExpr}.length; i++) {`);
        outLines.push(`${pad}    let __item: unknown;`);
        outLines.push(`${pad}    const __issueCount = ${issuesVar}.length;`);
        outLines.push(`${pad}    const __itemPath = ${pathExpr}.concat(i);`);
        emitNormalize(
          type.items,
          `${valueExpr}[i]`,
          "__item",
          "__itemPath",
          issuesVar,
          outLines,
          indent + 4,
        );
        outLines.push(`${pad}    if (${issuesVar}.length === __issueCount) __list.push(__item);`);
        outLines.push(`${pad}  }`);
        outLines.push(`${pad}  ${targetVar} = __list;`);
        outLines.push(`${pad}}`);
        return;
      case "record":
        outLines.push(`${pad}if (!__isRecord(${valueExpr})) {`);
        outLines.push(fail("invalid_type", '"Expected object record"'));
        outLines.push(`${pad}} else {`);
        outLines.push(`${pad}  const __recordOut: Record<string, unknown> = {};`);
        outLines.push(`${pad}  for (const __key of Object.keys(${valueExpr})) {`);
        outLines.push(`${pad}    let __recValue: unknown;`);
        outLines.push(`${pad}    const __issueCount = ${issuesVar}.length;`);
        outLines.push(`${pad}    const __keyPath = ${pathExpr}.concat(__key);`);
        emitNormalize(
          type.values,
          `${valueExpr}[__key]`,
          "__recValue",
          "__keyPath",
          issuesVar,
          outLines,
          indent + 4,
        );
        outLines.push(
          `${pad}    if (${issuesVar}.length === __issueCount) __recordOut[__key] = __recValue;`,
        );
        outLines.push(`${pad}  }`);
        outLines.push(`${pad}  ${targetVar} = __recordOut;`);
        outLines.push(`${pad}}`);
        return;
      case "ref": {
        const name = type.name;
        const target = contract.types[name];
        if (target.kind === "enum") {
          const arr = enumVarFor(target.values);
          outLines.push(
            `${pad}if (typeof ${valueExpr} !== "string" || !${arr}.includes(${valueExpr} as never)) {`,
          );
          outLines.push(
            fail(
              "invalid_value",
              JSON.stringify(
                `Expected one of ${target.values.map((v) => JSON.stringify(v)).join(" | ")}`,
              ),
            ),
          );
          outLines.push(`${pad}} else {`);
          outLines.push(`${pad}  ${targetVar} = ${valueExpr};`);
          outLines.push(`${pad}}`);
        } else {
          outLines.push(
            `${pad}${targetVar} = __read_${name}(${valueExpr}, ${pathExpr}, ${issuesVar});`,
          );
        }
        return;
      }
      default:
        throw new Error(`unsupported TS check kind ${type.kind}`);
    }
  };

  const emitUnionReader = (name, type) => {
    const disc = type.discriminator;
    const branches = type.variants.map((variant) => {
      const target = contract.types[variant.name];
      const tag = target.fields.find((f) => f.name === disc);
      return { name: variant.name, value: tag.type.value };
    });
    lines.push(
      `function __read_${name}(input: unknown, path: __Path, issues: __Issue[]): ${name} | undefined {`,
    );
    lines.push(`  if (!__isRecord(input)) {`);
    lines.push(`    issues.push({ path, code: "invalid_type", message: "Expected object" });`);
    lines.push(`    return undefined;`);
    lines.push(`  }`);
    lines.push(`  switch (input[${JSON.stringify(disc)}]) {`);
    for (const branch of branches) {
      lines.push(`    case ${JSON.stringify(branch.value)}:`);
      lines.push(`      return __read_${branch.name}(input, path, issues);`);
    }
    lines.push(`    default:`);
    lines.push(
      `      issues.push({ path: path.concat(${JSON.stringify(
        disc,
      )}), code: "invalid_value", message: ${JSON.stringify(
        `Invalid discriminator value. Expected ${branches.map((b) => JSON.stringify(b.value)).join(" | ")}`,
      )} });`,
    );
    lines.push(`      return undefined;`);
    lines.push(`  }`);
    lines.push(`}`);
    lines.push("");
  };

  const emitReader = (name, type) => {
    lines.push(
      `function __read_${name}(input: unknown, path: __Path, issues: __Issue[]): ${name} | undefined {`,
    );
    lines.push(`  if (!__isRecord(input)) {`);
    lines.push(`    issues.push({ path, code: "invalid_type", message: "Expected object" });`);
    lines.push(`    return undefined;`);
    lines.push(`  }`);
    lines.push(
      type.unknownKeys === "passthrough"
        ? `  const out: Record<string, unknown> = { ...input };`
        : `  const out: Record<string, unknown> = {};`,
    );
    for (const field of type.fields) {
      const key = JSON.stringify(field.name);
      const target = `path.concat(${key})`;
      lines.push(`  {`);
      lines.push(`    const __value = input[${key}];`);
      const assign = (indent) => {
        const p = " ".repeat(indent);
        lines.push(`${p}const __issueCount = issues.length;`);
        lines.push(`${p}let __parsed: unknown;`);
        emitNormalize(field.type, "__value", "__parsed", target, "issues", lines, indent);
        lines.push(`${p}if (issues.length === __issueCount) out[${key}] = __parsed;`);
      };
      if (field.optional || field.default !== undefined) {
        lines.push(`    if (__value !== undefined) {`);
        if (field.nullable) {
          lines.push(`      if (__value === null) {`);
          lines.push(`        out[${key}] = null;`);
          lines.push(`      } else {`);
          assign(8);
          lines.push(`      }`);
        } else {
          assign(6);
        }
        if (field.default !== undefined) {
          lines.push(`    } else {`);
          lines.push(`      out[${key}] = ${JSON.stringify(field.default)};`);
          lines.push(`    }`);
        } else {
          lines.push(`    }`);
        }
      } else {
        lines.push(`    if (__value === undefined) {`);
        lines.push(
          `      issues.push({ path: ${target}, code: "invalid_type", message: "Required field is missing" });`,
        );
        lines.push(`    } else if (__value === null) {`);
        if (field.nullable) {
          lines.push(`      out[${key}] = null;`);
        } else {
          lines.push(
            `      issues.push({ path: ${target}, code: "invalid_type", message: "Expected non-null value" });`,
          );
        }
        lines.push(`    } else {`);
        assign(6);
        lines.push(`    }`);
      }
      lines.push(`  }`);
    }
    lines.push(`  return out as unknown as ${name};`);
    lines.push(`}`);
    lines.push("");
  };

  for (const [name, type] of Object.entries(contract.types)) {
    if (type.kind === "discriminatedUnion") emitUnionReader(name, type);
  }
  for (const [name, type] of Object.entries(contract.types)) {
    if (type.kind === "object") emitReader(name, type);
  }
  for (const decl of enumDecls) lines.push(`const ${decl}`);
  lines.push("");
  lines.push("export const prototypeSchemas = {");
  for (const [message, ref] of Object.entries(contract.messages)) {
    const typeName = ref.$ref ?? ref.name;
    const root = contract.types[typeName];
    if (root.kind !== "object") throw new Error(`message ${message}: root must be object`);
    lines.push(`  ${JSON.stringify(message)}: {`);
    lines.push(`    safeParse(input: unknown): ValidationResult<${typeName}> {`);
    lines.push(`      const issues: __Issue[] = [];`);
    lines.push(`      const data = __read_${typeName}(input, [], issues);`);
    lines.push(`      if (issues.length > 0) return { success: false, error: { issues } };`);
    lines.push(`      return { success: true, data: data as ${typeName} };`);
    lines.push(`    },`);
    lines.push(`    parse(input: unknown): ${typeName} {`);
    lines.push(`      const result = this.safeParse(input);`);
    lines.push(`      if (!result.success) throw new ValidationError(result.error.issues);`);
    lines.push(`      return result.data;`);
    lines.push(`    },`);
    lines.push(`  },`);
  }
  lines.push("} as const;");
  lines.push("");
  return lines.join("\n");
}

// ---------------------------------------------------------------------------------------------
// Go DTO
// ---------------------------------------------------------------------------------------------

function goName(name) {
  return name.charAt(0).toUpperCase() + name.slice(1);
}

function goEnumConstName(typeName, value) {
  const clean = value
    .split(/[^a-zA-Z0-9]+/)
    .filter(Boolean)
    .map((part) => part.charAt(0).toUpperCase() + part.slice(1))
    .join("");
  return `${typeName}${clean || "Value"}`;
}

function goTypeOf(type, field) {
  let base;
  switch (type.kind) {
    case "string":
      base = "string";
      break;
    case "number":
      base = type.integer ? "int" : "float64";
      break;
    case "boolean":
      base = "bool";
      break;
    case "unknown":
      base = "any";
      break;
    case "literal":
    case "enum":
      base = "string";
      break;
    case "array":
      base = `[]${goTypeOf(type.items, null)}`;
      break;
    case "record":
      base = `map[string]${goTypeOf(type.values, null)}`;
      break;
    case "ref":
      base = type.name;
      break;
    default:
      throw new Error(`unsupported Go type kind ${type.kind}`);
  }
  if (!field) return base;
  if (field.nullable && type.kind !== "unknown") {
    return `Nullable[${base}]`;
  }
  if (field.optional || field.default !== undefined) {
    if (type.kind === "unknown") return "any";
    return `*${base}`;
  }
  return base;
}

function goTag(field) {
  const optional = field.optional || field.default !== undefined;
  if (optional && field.nullable) return `\`json:"${field.name},omitzero"\``;
  return optional ? `\`json:"${field.name},omitempty"\`` : `\`json:"${field.name}"\``;
}

function goUnionFields(name, type, contract) {
  const variants = type.variants.map((variant) => contract.types[variant.name]);
  const stringLike = (t) => ["string", "literal", "enum"].includes(t.kind);
  const commonRequired = new Set();
  for (const field of variants[0].fields) {
    if (field.optional || field.default !== undefined || field.nullable || !stringLike(field.type))
      continue;
    const inEvery = variants.every((target) => {
      const peer = target.fields.find((f) => f.name === field.name);
      return (
        peer &&
        !peer.optional &&
        peer.default === undefined &&
        !peer.nullable &&
        stringLike(peer.type)
      );
    });
    if (inEvery) commonRequired.add(field.name);
  }
  const seen = new Map();
  const merged = [];
  for (const target of variants) {
    for (const field of target.fields) {
      const isCommon = commonRequired.has(field.name);
      let goType;
      if (isCommon) {
        goType = "string";
      } else if (field.type.kind === "unknown") {
        goType = "any";
      } else {
        goType = `Nullable[${goTypeOf(field.type, null)}]`;
      }
      if (seen.has(field.name)) {
        if (seen.get(field.name).goType !== goType) {
          throw new Error(
            `Go union ${name}: field ${field.name} type mismatch ${seen.get(field.name).goType} vs ${goType}`,
          );
        }
        continue;
      }
      const mergedField = isCommon
        ? field
        : { ...field, optional: true, default: undefined, nullable: true };
      const next = { field: mergedField, goType };
      seen.set(field.name, next);
      merged.push(next);
    }
  }
  return merged;
}

function generateGo(contract, packageName = "protocoldto") {
  const lines = [];
  lines.push(
    "// Code generated by prototype/protocol-codegen/generate.mjs — issue #403 H2 prototype. DO NOT EDIT.",
  );
  lines.push("// Source: prototype/protocol-codegen/contract.json");
  lines.push("");
  lines.push(`package ${packageName}`);
  lines.push("");
  lines.push('import "encoding/json"');
  lines.push("");
  lines.push("// Nullable distinguishes an explicit JSON null from an omitted optional key.");
  lines.push("type Nullable[T any] struct {");
  lines.push("\tPresent bool");
  lines.push("\tValue   *T");
  lines.push("}");
  lines.push("");
  lines.push("func (n Nullable[T]) IsZero() bool {");
  lines.push("\treturn !n.Present");
  lines.push("}");
  lines.push("");
  lines.push("func (n Nullable[T]) MarshalJSON() ([]byte, error) {");
  lines.push("\tif n.Value == nil {");
  lines.push('\t\treturn []byte("null"), nil');
  lines.push("\t}");
  lines.push("\treturn json.Marshal(*n.Value)");
  lines.push("}");
  lines.push("");
  lines.push("func (n *Nullable[T]) UnmarshalJSON(data []byte) error {");
  lines.push("\tn.Present = true");
  lines.push('\tif string(data) == "null" {');
  lines.push("\t\tn.Value = nil");
  lines.push("\t\treturn nil");
  lines.push("\t}");
  lines.push("\tvar value T");
  lines.push("\tif err := json.Unmarshal(data, &value); err != nil {");
  lines.push("\t\treturn err");
  lines.push("\t}");
  lines.push("\tn.Value = &value");
  lines.push("\treturn nil");
  lines.push("}");
  lines.push("");

  for (const [name, type] of Object.entries(contract.types)) {
    if (type.kind === "enum") {
      lines.push(`type ${name} string`);
      lines.push("");
      lines.push("const (");
      for (const value of type.values) {
        lines.push(`\t${goEnumConstName(name, value)} ${name} = ${JSON.stringify(value)}`);
      }
      lines.push(")");
      lines.push("");
    } else if (type.kind === "discriminatedUnion") {
      const merged = goUnionFields(name, type, contract);
      lines.push(
        `// ${name} flattens the discriminated union variants ${type.variants
          .map((v) => v.name)
          .join(", ")}.`,
      );
      lines.push(`type ${name} struct {`);
      for (const { field, goType } of merged) {
        lines.push(`\t${goName(field.name)} ${goType} ${goTag(field)}`);
      }
      lines.push("}");
      lines.push("");
    } else if (type.kind === "object") {
      lines.push(`type ${name} struct {`);
      for (const field of type.fields) {
        lines.push(`\t${goName(field.name)} ${goTypeOf(field.type, field)} ${goTag(field)}`);
      }
      lines.push("}");
      lines.push("");
    } else {
      lines.push(`type ${name} ${goTypeOf(type, null)}`);
      lines.push("");
    }
  }

  const formatted = spawnSync("gofmt", [], { input: lines.join("\n"), encoding: "utf8" });
  if (formatted.status !== 0) throw new Error(`gofmt failed: ${formatted.stderr}`);
  return formatted.stdout;
}

export function generateArtifacts(contract = loadContract()) {
  return {
    typescript: generateTypeScript(contract),
    go: generateGo(contract),
  };
}

function parseArgs(argv) {
  const args = { contract: resolve(HERE, "contract.json"), outDir: resolve(HERE, "generated") };
  for (let i = 0; i < argv.length; i++) {
    if (argv[i] === "--contract") args.contract = resolve(argv[++i]);
    else if (argv[i] === "--out-dir") args.outDir = resolve(argv[++i]);
    else throw new Error(`unknown argument ${argv[i]}`);
  }
  return args;
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const args = parseArgs(process.argv.slice(2));
  const contract = loadContract(args.contract);
  const artifacts = generateArtifacts(contract);
  mkdirSync(args.outDir, { recursive: true });
  writeFileSync(resolve(args.outDir, "protocol_validator.gen.ts"), artifacts.typescript);
  writeFileSync(resolve(args.outDir, "protocol_dto.go"), artifacts.go);
  console.info(`generated TS validator and Go DTO into ${args.outDir}`);
}
