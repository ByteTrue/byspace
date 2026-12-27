import { spawnSync } from "node:child_process";

function fail(condition, message) {
  if (!condition) throw new Error(message);
}

function checkStringType(type, where) {
  if (type.minLength !== undefined) {
    fail(
      Number.isInteger(type.minLength) && type.minLength >= 0,
      `${where}: minLength must be a non-negative integer`,
    );
  }
  if (type.pattern !== undefined)
    fail(type.pattern === "\\S", `${where}: unsupported string pattern`);
}

function checkEnumType(type, where) {
  fail(Array.isArray(type.values) && type.values.length > 0, `${where}: enum needs values`);
  fail(new Set(type.values).size === type.values.length, `${where}: duplicate enum value`);
  fail(
    type.values.every((value) => typeof value === "string"),
    `${where}: enum values must be strings`,
  );
}

function checkFieldDefault(field, where) {
  if (field.default === undefined) return;
  const leaf = field.type.kind;
  fail(
    ["string", "number", "boolean", "enum", "literal"].includes(leaf),
    `${where}: default is allowed on primitive leaves only`,
  );
  fail(
    field.default === null ||
      typeof field.default === leaf ||
      (leaf === "enum" && typeof field.default === "string") ||
      (leaf === "literal" && field.default === field.type.value),
    `${where}: default does not match its primitive leaf`,
  );
}

function checkObjectContract(type, where, checkType) {
  fail(Array.isArray(type.fields), `${where}: object needs fields`);
  fail(
    type.unknownKeys === undefined ||
      type.unknownKeys === "strip" ||
      type.unknownKeys === "passthrough",
    `${where}: unsupported unknown-key policy ${type.unknownKeys}`,
  );
  const seen = new Set();
  for (const field of type.fields) {
    fail(Boolean(field.name) && !seen.has(field.name), `${where}: duplicate field`);
    seen.add(field.name);
    checkType(field.type, `${where}.${field.name}`);
    checkFieldDefault(field, `${where}.${field.name}`);
  }
}

function checkUnionContract(contract, type, where) {
  fail(
    typeof type.discriminator === "string" && type.discriminator.length > 0,
    `${where}: union needs discriminator`,
  );
  const values = new Set();
  for (const variant of type.variants) {
    fail(variant.kind === "ref", `${where}: union variants must be refs`);
    const target = contract.types[variant.name];
    fail(
      target && target.kind === "object",
      `${where}: union variant ${variant.name} must be an object`,
    );
    const tag = target.fields.find((field) => field.name === type.discriminator);
    fail(
      tag &&
        tag.type.kind === "literal" &&
        !tag.optional &&
        !tag.nullable &&
        tag.default === undefined,
      `${where}: variant ${variant.name} lacks required literal discriminator`,
    );
    fail(!values.has(tag.type.value), `${where}: duplicate discriminator`);
    values.add(tag.type.value);
  }
}

export function validateContract(contract) {
  fail(contract.contractVersion === 1, "unsupported contractVersion");
  fail(contract.types && contract.messages, "contract needs types and messages");
  const names = new Set(Object.keys(contract.types));
  const checkType = (type, where) => {
    fail(type && typeof type === "object", `${where}: missing type`);
    switch (type.kind) {
      case "string":
        checkStringType(type, where);
        return;
      case "number":
        if (type.minimum !== undefined) {
          fail(
            typeof type.minimum === "number" && Number.isFinite(type.minimum),
            `${where}: minimum must be a finite number`,
          );
        }
        return;
      case "boolean":
      case "unknown":
        return;
      case "literal":
        fail(typeof type.value === "string", `${where}: literal must be a string`);
        return;
      case "enum":
        checkEnumType(type, where);
        return;
      case "array":
        checkType(type.items, `${where}[]`);
        return;
      case "record":
        checkType(type.values, `${where} record`);
        return;
      case "ref":
        fail(names.has(type.name), `${where}: unknown ref ${type.name}`);
        return;
      case "object":
        checkObjectContract(type, where, checkType);
        return;
      case "discriminatedUnion":
        checkUnionContract(contract, type, where);
        return;
      default:
        throw new Error(`${where}: unknown type kind ${type.kind}`);
    }
  };
  for (const [name, type] of Object.entries(contract.types)) checkType(type, name);
  for (const [message, ref] of Object.entries(contract.messages)) {
    const name = ref.$ref ?? ref.name;
    fail(
      (ref.kind === undefined || ref.kind === "ref") && typeof name === "string" && names.has(name),
      `message ${message}: must reference a type`,
    );
  }
}

function tsTypeOf(type) {
  switch (type.kind) {
    case "string":
      return "string";
    case "number":
      return "number";
    case "boolean":
      return "boolean";
    case "unknown":
      return "unknown";
    case "literal":
      return JSON.stringify(type.value);
    case "enum":
      return type.values.map((value) => JSON.stringify(value)).join(" | ");
    case "array":
      return `Array<${tsTypeOf(type.items)}>`;
    case "record":
      return `Record<string, ${tsTypeOf(type.values)}>`;
    case "ref":
      return type.name;
    case "discriminatedUnion":
      return type.variants.map((variant) => variant.name).join(" | ");
    default:
      throw new Error(`unsupported TS type kind ${type.kind}`);
  }
}

function emitTsInterface(name, type, lines) {
  if (type.kind === "enum") {
    lines.push(
      `export type ${name} = ${type.values.map((value) => JSON.stringify(value)).join(" | ")};`,
    );
    return;
  }
  if (type.kind === "discriminatedUnion") {
    lines.push(
      `export type ${name} = ${type.variants.map((variant) => variant.name).join(" | ")};`,
    );
    return;
  }
  if (type.kind !== "object") {
    lines.push(`export type ${name} = ${tsTypeOf(type)};`);
    return;
  }
  lines.push(`export interface ${name} {`);
  for (const field of type.fields) {
    const optional = field.optional && field.default === undefined ? "?" : "";
    const nullable = field.nullable ? " | null" : "";
    lines.push(`  ${field.name}${optional}: ${tsTypeOf(field.type)}${nullable};`);
  }
  lines.push("}");
}

function unionVariantsFor(contract, type) {
  return type.variants.map((variant) => {
    const target = contract.types[variant.name];
    const field = target.fields.find((entry) => entry.name === type.discriminator);
    return { name: variant.name, tag: field.type.value };
  });
}

function tsDescriptorForType(contract, type) {
  if (type.kind === "discriminatedUnion") {
    return {
      kind: "discriminatedUnion",
      discriminator: type.discriminator,
      variants: unionVariantsFor(contract, type),
    };
  }
  if (type.kind === "object") {
    return {
      kind: "object",
      ...(type.unknownKeys === "passthrough" ? { unknownKeys: "passthrough" } : {}),
      fields: type.fields.map((field) => ({
        name: field.name,
        type: field.type,
        ...(field.optional ? { optional: true } : {}),
        ...(field.nullable ? { nullable: true } : {}),
        ...(field.default !== undefined ? { default: field.default } : {}),
      })),
    };
  }
  if (type.kind === "enum") return { kind: "enum", values: [...type.values] };
  throw new Error(`unsupported named type kind ${type.kind}`);
}

function emitTsDescriptorValue(value, indent) {
  const pad = " ".repeat(indent);
  if (Array.isArray(value)) {
    if (value.length === 0) return "[]";
    const items = value.map(
      (item) => `${" ".repeat(indent + 2)}${emitTsDescriptorValue(item, indent + 2)}`,
    );
    return `[\n${items.join(",\n")},\n${pad}]`;
  }
  if (value && typeof value === "object") {
    const keys = Object.keys(value);
    if (keys.length === 0) return "{}";
    const entries = keys.map(
      (key) =>
        `${" ".repeat(indent + 2)}${JSON.stringify(key)}: ${emitTsDescriptorValue(value[key], indent + 2)}`,
    );
    return `{\n${entries.join(",\n")},\n${pad}}`;
  }
  return JSON.stringify(value);
}

export function generateTypeScript(contract, metadata) {
  const lines = [];
  lines.push(
    `// AUTO-GENERATED by scripts/generate-protocol-domain.mjs from ${metadata.source}. DO NOT EDIT.`,
  );
  lines.push(
    "// The canonical Zod schemas remain the authoring source; this file is derived output.",
  );
  lines.push("");
  lines.push("export type __Path = Array<string | number>;");
  lines.push("export interface __Issue {");
  lines.push("  path: __Path;");
  lines.push("  code: string;");
  lines.push("  message: string;");
  lines.push("}");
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
  lines.push("interface __StringSchema {");
  lines.push('  kind: "string";');
  lines.push("  minLength?: number;");
  lines.push("  pattern?: string;");
  lines.push("}");
  lines.push("interface __NumberSchema {");
  lines.push('  kind: "number";');
  lines.push("  integer?: boolean;");
  lines.push("  minimum?: number;");
  lines.push("}");
  lines.push("interface __BooleanSchema {");
  lines.push('  kind: "boolean";');
  lines.push("}");
  lines.push("interface __UnknownSchema {");
  lines.push('  kind: "unknown";');
  lines.push("}");
  lines.push("interface __LiteralSchema {");
  lines.push('  kind: "literal";');
  lines.push("  value: string;");
  lines.push("}");
  lines.push("interface __EnumSchema {");
  lines.push('  kind: "enum";');
  lines.push("  values: string[];");
  lines.push("}");
  lines.push("interface __ArraySchema {");
  lines.push('  kind: "array";');
  lines.push("  items: __Schema;");
  lines.push("}");
  lines.push("interface __RecordSchema {");
  lines.push('  kind: "record";');
  lines.push("  values: __Schema;");
  lines.push("}");
  lines.push("interface __ReferenceSchema {");
  lines.push('  kind: "ref";');
  lines.push("  name: string;");
  lines.push("}");
  lines.push(
    "type __Schema = __StringSchema | __NumberSchema | __BooleanSchema | __UnknownSchema | __LiteralSchema | __EnumSchema | __ArraySchema | __RecordSchema | __ReferenceSchema;",
  );
  lines.push("interface __FieldDescriptor {");
  lines.push("  name: string;");
  lines.push("  type: __Schema;");
  lines.push("  optional?: boolean;");
  lines.push("  nullable?: boolean;");
  lines.push("  default?: unknown;");
  lines.push("}");
  lines.push("interface __ObjectType {");
  lines.push('  kind: "object";');
  lines.push('  unknownKeys?: "passthrough" | "strip";');
  lines.push("  fields: __FieldDescriptor[];");
  lines.push("}");
  lines.push("interface __UnionVariantDescriptor {");
  lines.push("  name: string;");
  lines.push("  tag: string;");
  lines.push("}");
  lines.push("interface __DiscriminatedUnionType {");
  lines.push('  kind: "discriminatedUnion";');
  lines.push("  discriminator: string;");
  lines.push("  variants: __UnionVariantDescriptor[];");
  lines.push("}");
  lines.push("interface __EnumType {");
  lines.push('  kind: "enum";');
  lines.push("  values: string[];");
  lines.push("}");
  lines.push("type __NamedType = __ObjectType | __DiscriminatedUnionType | __EnumType;");
  lines.push("interface __ProtocolContract {");
  lines.push("  types: Record<string, __NamedType>;");
  lines.push("  messages: Record<string, string>;");
  lines.push("}");
  lines.push("");
  for (const [name, type] of Object.entries(contract.types)) {
    emitTsInterface(name, type, lines);
    lines.push("");
  }
  const descriptor = {
    types: Object.fromEntries(
      Object.entries(contract.types).map(([name, type]) => [
        name,
        tsDescriptorForType(contract, type),
      ]),
    ),
    messages: Object.fromEntries(
      Object.entries(contract.messages).map(([message, ref]) => [message, ref.$ref ?? ref.name]),
    ),
  };
  lines.push(`const __contract: __ProtocolContract = ${emitTsDescriptorValue(descriptor, 0)};`);
  lines.push("");
  lines.push("function __isRecord(value: unknown): value is Record<string, unknown> {");
  lines.push('  return typeof value === "object" && value !== null && !Array.isArray(value);');
  lines.push("}");
  lines.push("");
  lines.push(
    "function __pushIssue(issues: __Issue[], path: __Path, code: string, message: string): void {",
  );
  lines.push("  issues.push({ path, code, message });");
  lines.push("}");
  lines.push("");
  lines.push("function __cast<T>(value: unknown): T {");
  lines.push("  return value as T;");
  lines.push("}");
  lines.push("");
  lines.push(
    "function __validateString(value: unknown, schema: __StringSchema, path: __Path, issues: __Issue[]): string | undefined {",
  );
  lines.push('  if (typeof value !== "string") {');
  lines.push('    __pushIssue(issues, path, "invalid_type", "Expected string");');
  lines.push("    return undefined;");
  lines.push("  }");
  lines.push("  if (schema.minLength !== undefined && value.length < schema.minLength) {");
  lines.push(
    '    __pushIssue(issues, path, "too_small", `Expected at least ${schema.minLength} character(s)`);',
  );
  lines.push("    return undefined;");
  lines.push("  }");
  lines.push('  if (schema.pattern === "\\\\S" && !/\\S/.test(value)) {');
  lines.push(
    '    __pushIssue(issues, path, "too_small", "Expected a string containing a non-whitespace character");',
  );
  lines.push("    return undefined;");
  lines.push("  }");
  lines.push("  return value;");
  lines.push("}");
  lines.push("");
  lines.push(
    "function __validateNumber(value: unknown, schema: __NumberSchema, path: __Path, issues: __Issue[]): number | undefined {",
  );
  lines.push('  if (typeof value !== "number" || !Number.isFinite(value)) {');
  lines.push('    __pushIssue(issues, path, "invalid_type", "Expected finite number");');
  lines.push("    return undefined;");
  lines.push("  }");
  lines.push("  let valid = true;");
  lines.push("  if (schema.integer === true && !Number.isInteger(value)) {");
  lines.push('    __pushIssue(issues, path, "invalid_type", "Expected integer");');
  lines.push("    valid = false;");
  lines.push("  }");
  lines.push("  if (schema.minimum !== undefined && value < schema.minimum) {");
  lines.push('    __pushIssue(issues, path, "too_small", `Expected number >= ${schema.minimum}`);');
  lines.push("    valid = false;");
  lines.push("  }");
  lines.push("  return valid ? value : undefined;");
  lines.push("}");
  lines.push("");
  lines.push(
    "function __validateBoolean(value: unknown, path: __Path, issues: __Issue[]): boolean | undefined {",
  );
  lines.push('  if (typeof value !== "boolean") {');
  lines.push('    __pushIssue(issues, path, "invalid_type", "Expected boolean");');
  lines.push("    return undefined;");
  lines.push("  }");
  lines.push("  return value;");
  lines.push("}");
  lines.push("");
  lines.push(
    "function __validateLiteral(value: unknown, schema: __LiteralSchema, path: __Path, issues: __Issue[]): string | undefined {",
  );
  lines.push("  if (value !== schema.value) {");
  lines.push(
    '    __pushIssue(issues, path, "invalid_value", `Expected ${JSON.stringify(schema.value)}`);',
  );
  lines.push("    return undefined;");
  lines.push("  }");
  lines.push("  return value;");
  lines.push("}");
  lines.push("");
  lines.push(
    "function __validateEnum(value: unknown, schema: __EnumSchema, path: __Path, issues: __Issue[]): string | undefined {",
  );
  lines.push('  if (typeof value !== "string" || !schema.values.includes(value)) {');
  lines.push(
    '    __pushIssue(issues, path, "invalid_value", `Expected one of ${schema.values.map((item) => JSON.stringify(item)).join(" | ")}`);',
  );
  lines.push("    return undefined;");
  lines.push("  }");
  lines.push("  return value;");
  lines.push("}");
  lines.push("");
  lines.push(
    "function __validateArray(value: unknown, schema: __ArraySchema, contract: __ProtocolContract, path: __Path, issues: __Issue[]): unknown[] | undefined {",
  );
  lines.push("  if (!Array.isArray(value)) {");
  lines.push('    __pushIssue(issues, path, "invalid_type", "Expected array");');
  lines.push("    return undefined;");
  lines.push("  }");
  lines.push("  const output: unknown[] = [];");
  lines.push("  for (let index = 0; index < value.length; index++) {");
  lines.push("    const before = issues.length;");
  lines.push(
    "    const item = __validateValue(value[index], schema.items, contract, path.concat(index), issues);",
  );
  lines.push("    if (issues.length === before) output.push(item);");
  lines.push("  }");
  lines.push("  return output;");
  lines.push("}");
  lines.push("");
  lines.push(
    "function __validateRecord(value: unknown, schema: __RecordSchema, contract: __ProtocolContract, path: __Path, issues: __Issue[]): Record<string, unknown> | undefined {",
  );
  lines.push("  if (!__isRecord(value)) {");
  lines.push('    __pushIssue(issues, path, "invalid_type", "Expected object record");');
  lines.push("    return undefined;");
  lines.push("  }");
  lines.push("  const output: Record<string, unknown> = {};");
  lines.push("  for (const key of Object.keys(value)) {");
  lines.push("    const before = issues.length;");
  lines.push(
    "    const item = __validateValue(value[key], schema.values, contract, path.concat(key), issues);",
  );
  lines.push("    if (issues.length === before) output[key] = item;");
  lines.push("  }");
  lines.push("  return output;");
  lines.push("}");
  lines.push("");
  lines.push(
    "function __validateField(input: Record<string, unknown>, output: Record<string, unknown>, field: __FieldDescriptor, contract: __ProtocolContract, path: __Path, issues: __Issue[]): void {",
  );
  lines.push("  const value = input[field.name];");
  lines.push("  const fieldPath = path.concat(field.name);");
  lines.push("  if (value === undefined) {");
  lines.push("    if (field.default !== undefined) {");
  lines.push("      output[field.name] = field.default;");
  lines.push("      return;");
  lines.push("    }");
  lines.push("    if (field.optional === true) return;");
  lines.push('    __pushIssue(issues, fieldPath, "invalid_type", "Required field is missing");');
  lines.push("    return;");
  lines.push("  }");
  lines.push("  if (value === null) {");
  lines.push("    if (field.nullable === true) {");
  lines.push("      output[field.name] = null;");
  lines.push("      return;");
  lines.push("    }");
  lines.push("    if (field.optional !== true && field.default === undefined) {");
  lines.push('      __pushIssue(issues, fieldPath, "invalid_type", "Expected non-null value");');
  lines.push("      return;");
  lines.push("    }");
  lines.push("  }");
  lines.push("  const before = issues.length;");
  lines.push("  const parsed = __validateValue(value, field.type, contract, fieldPath, issues);");
  lines.push("  if (issues.length === before) output[field.name] = parsed;");
  lines.push("}");
  lines.push("");
  lines.push(
    "function __validateObject(value: unknown, schema: __ObjectType, contract: __ProtocolContract, path: __Path, issues: __Issue[]): Record<string, unknown> | undefined {",
  );
  lines.push("  if (!__isRecord(value)) {");
  lines.push('    __pushIssue(issues, path, "invalid_type", "Expected object");');
  lines.push("    return undefined;");
  lines.push("  }");
  lines.push(
    '  const output: Record<string, unknown> = schema.unknownKeys === "passthrough" ? { ...value } : {};',
  );
  lines.push("  for (const field of schema.fields) {");
  lines.push("    __validateField(value, output, field, contract, path, issues);");
  lines.push("  }");
  lines.push("  return output;");
  lines.push("}");
  lines.push("");
  lines.push(
    "function __validateUnion(value: unknown, schema: __DiscriminatedUnionType, contract: __ProtocolContract, path: __Path, issues: __Issue[]): unknown {",
  );
  lines.push("  if (!__isRecord(value)) {");
  lines.push('    __pushIssue(issues, path, "invalid_type", "Expected object");');
  lines.push("    return undefined;");
  lines.push("  }");
  lines.push("  const discriminator = value[schema.discriminator];");
  lines.push("  for (const variant of schema.variants) {");
  lines.push("    if (discriminator === variant.tag) {");
  lines.push("      return __validateNamed(value, variant.name, contract, path, issues);");
  lines.push("    }");
  lines.push("  }");
  lines.push(
    '  const expected = schema.variants.map((variant) => JSON.stringify(variant.tag)).join(" | ");',
  );
  lines.push(
    '  __pushIssue(issues, path.concat(schema.discriminator), "invalid_value", `Invalid discriminator value. Expected ${expected}`);',
  );
  lines.push("  return undefined;");
  lines.push("}");
  lines.push("");
  lines.push(
    "function __validateNamed(value: unknown, name: string, contract: __ProtocolContract, path: __Path, issues: __Issue[]): unknown {",
  );
  lines.push("  const schema = contract.types[name];");
  lines.push("  if (!schema) throw new Error(`Unknown generated protocol type: ${name}`);");
  lines.push(
    '  if (schema.kind === "object") return __validateObject(value, schema, contract, path, issues);',
  );
  lines.push(
    '  if (schema.kind === "discriminatedUnion") return __validateUnion(value, schema, contract, path, issues);',
  );
  lines.push("  return __validateEnum(value, schema, path, issues);");
  lines.push("}");
  lines.push("");
  lines.push(
    "function __validateValue(value: unknown, schema: __Schema, contract: __ProtocolContract, path: __Path, issues: __Issue[]): unknown {",
  );
  lines.push("  switch (schema.kind) {");
  lines.push('    case "string":');
  lines.push("      return __validateString(value, schema, path, issues);");
  lines.push('    case "number":');
  lines.push("      return __validateNumber(value, schema, path, issues);");
  lines.push('    case "boolean":');
  lines.push("      return __validateBoolean(value, path, issues);");
  lines.push('    case "unknown":');
  lines.push("      return value;");
  lines.push('    case "literal":');
  lines.push("      return __validateLiteral(value, schema, path, issues);");
  lines.push('    case "enum":');
  lines.push("      return __validateEnum(value, schema, path, issues);");
  lines.push('    case "array":');
  lines.push("      return __validateArray(value, schema, contract, path, issues);");
  lines.push('    case "record":');
  lines.push("      return __validateRecord(value, schema, contract, path, issues);");
  lines.push('    case "ref":');
  lines.push("      return __validateNamed(value, schema.name, contract, path, issues);");
  lines.push("    default:");
  lines.push('      throw new Error("Unknown generated schema kind");');
  lines.push("  }");
  lines.push("}");
  lines.push("");
  lines.push(
    "function __safeParse<T>(contract: __ProtocolContract, message: string, input: unknown): ValidationResult<T> {",
  );
  lines.push("  const rootName = contract.messages[message];");
  lines.push("  if (!rootName) throw new Error(`Unknown generated protocol message: ${message}`);");
  lines.push("  const issues: __Issue[] = [];");
  lines.push("  const data = __validateNamed(input, rootName, contract, [], issues);");
  lines.push("  if (issues.length > 0) return { success: false, error: { issues } };");
  lines.push("  return { success: true, data: __cast<T>(data) };");
  lines.push("}");
  lines.push("");
  lines.push("export const protocolSchemas = {");
  for (const [message, ref] of Object.entries(contract.messages)) {
    const typeName = ref.$ref ?? ref.name;
    lines.push(`  ${JSON.stringify(message)}: {`);
    lines.push(`    safeParse(input: unknown): ValidationResult<${typeName}> {`);
    lines.push(
      `      return __safeParse<${typeName}>(__contract, ${JSON.stringify(message)}, input);`,
    );
    lines.push("    },");
    lines.push(`    parse(input: unknown): ${typeName} {`);
    lines.push(
      `      const result = __safeParse<${typeName}>(__contract, ${JSON.stringify(message)}, input);`,
    );
    lines.push("      if (!result.success) throw new ValidationError(result.error.issues);");
    lines.push("      return result.data;");
    lines.push("    },");
    lines.push("  },");
  }
  lines.push("} as const;");
  lines.push("");
  return lines.join("\n");
}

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
  if (field.nullable && type.kind !== "unknown") return `Nullable[${base}]`;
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
  const stringLike = (item) => ["string", "literal", "enum"].includes(item.kind);
  const commonRequired = new Set();
  for (const field of variants[0].fields) {
    if (
      field.optional ||
      field.default !== undefined ||
      field.nullable ||
      !stringLike(field.type)
    ) {
      continue;
    }
    const inEvery = variants.every((target) => {
      const peer = target.fields.find((entry) => entry.name === field.name);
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
      if (isCommon) goType = "string";
      else if (field.type.kind === "unknown") goType = "any";
      else goType = `Nullable[${goTypeOf(field.type, null)}]`;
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

export function generateGoSupport(packageName, metadata) {
  const lines = [];
  lines.push(
    `// Code generated by scripts/generate-protocol-domain.mjs from ${metadata.source}. DO NOT EDIT.`,
  );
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
  return lines.join("\n");
}

export function generateGo(contract, packageName, metadata) {
  const lines = [];
  lines.push(
    `// Code generated by scripts/generate-protocol-domain.mjs from ${metadata.source}. DO NOT EDIT.`,
  );
  lines.push("");
  lines.push(`package ${packageName}`);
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
          .map((variant) => variant.name)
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
