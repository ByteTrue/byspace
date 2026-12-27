import { spawnSync } from "node:child_process";

function fail(condition, message) {
  if (!condition) throw new Error(message);
}

function isScalarLiteral(value) {
  return (
    value === null ||
    typeof value === "string" ||
    typeof value === "number" ||
    typeof value === "boolean"
  );
}

function isStringLikeType(contract, type, seen = new Set()) {
  if (!type) return false;
  if (["string", "literal", "enum"].includes(type.kind)) {
    return type.kind !== "literal" || typeof type.value === "string";
  }
  if (type.kind === "ref") {
    if (seen.has(type.name)) return false;
    seen.add(type.name);
    return isStringLikeType(contract, contract.types[type.name], seen);
  }
  return false;
}

function checkStringType(type, where) {
  for (const key of ["minLength", "maxLength"]) {
    if (type[key] !== undefined) {
      fail(
        Number.isInteger(type[key]) && type[key] >= 0,
        `${where}: ${key} must be a non-negative integer`,
      );
    }
  }
  fail(type.pattern === undefined || typeof type.pattern === "string", `${where}: invalid pattern`);
  fail(
    type.patternFlags === undefined || typeof type.patternFlags === "string",
    `${where}: invalid pattern flags`,
  );
  fail(
    type.format === undefined || type.format === "guid",
    `${where}: unsupported string format ${type.format}`,
  );
  fail(type.trimmed === undefined || type.trimmed === true, `${where}: invalid trim flag`);
}

function checkNumberType(type, where) {
  for (const key of ["minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum"]) {
    if (type[key] !== undefined) {
      fail(
        typeof type[key] === "number" && Number.isFinite(type[key]),
        `${where}: ${key} must be a finite number`,
      );
    }
  }
  fail(type.integer === undefined || type.integer === true, `${where}: invalid integer flag`);
}

function checkEnumType(type, where) {
  fail(Array.isArray(type.values) && type.values.length > 0, `${where}: enum needs values`);
  fail(new Set(type.values).size === type.values.length, `${where}: duplicate enum value`);
  fail(
    type.values.every((value) => typeof value === "string"),
    `${where}: enum values must be strings`,
  );
}

function checkFieldDefault(contract, field, where) {
  if (!Object.prototype.hasOwnProperty.call(field, "default")) return;
  const value = field.default;
  const leaf = field.type.kind;
  if (value === null) {
    fail(
      field.nullable === true || (leaf === "literal" && field.type.value === null),
      `${where}: null default requires a nullable field`,
    );
    return;
  }
  fail(
    ["string", "number", "boolean", "enum", "literal"].includes(leaf),
    `${where}: default is allowed on primitive leaves only`,
  );
  if (value === undefined) fail(false, `${where}: default value could not be resolved`);
  fail(
    typeof value === leaf ||
      (leaf === "number" && typeof value === "number" && Number.isFinite(value)) ||
      (leaf === "enum" && typeof value === "string" && field.type.values.includes(value)) ||
      (leaf === "literal" && value === field.type.value),
    `${where}: default does not match its primitive leaf`,
  );
}

function checkObjectContract(contract, type, where, checkType) {
  fail(Array.isArray(type.fields), `${where}: object needs fields`);
  fail(
    type.unknownKeys === undefined ||
      type.unknownKeys === "strip" ||
      type.unknownKeys === "passthrough" ||
      type.unknownKeys === "strict" ||
      type.unknownKeys === "catchall",
    `${where}: unsupported unknown-key policy ${type.unknownKeys}`,
  );
  if (type.unknownKeys === "catchall") {
    fail(Boolean(type.catchall), `${where}: catchall object needs a catchall schema`);
    checkType(type.catchall, `${where} catchall`);
  } else {
    fail(!type.catchall, `${where}: catchall schema requires catchall unknown-key policy`);
  }
  const seen = new Set();
  for (const field of type.fields) {
    fail(Boolean(field.name) && !seen.has(field.name), `${where}: duplicate field`);
    seen.add(field.name);
    checkType(field.type, `${where}.${field.name}`);
    checkFieldDefault(contract, field, `${where}.${field.name}`);
  }
}

function leafObjectTypes(contract, name, seen = new Set()) {
  if (seen.has(name)) return [];
  seen.add(name);
  const target = contract.types[name];
  if (!target) throw new Error(`unknown union type ${name}`);
  if (target.kind === "object") return [target];
  if (target.kind === "discriminatedUnion" || target.kind === "union") {
    const leaves = [];
    for (const variant of target.variants) {
      if (variant.kind === "ref") {
        leaves.push(...leafObjectTypes(contract, variant.name, seen));
      }
    }
    return leaves;
  }
  return [];
}

function variantTags(contract, name, discriminator) {
  const leaves = leafObjectTypes(contract, name);
  const tags = [];
  for (const leaf of leaves) {
    const tag = leaf.fields.find((field) => field.name === discriminator);
    if (
      !tag ||
      tag.optional ||
      tag.nullable ||
      Object.prototype.hasOwnProperty.call(tag, "default")
    ) {
      throw new Error(
        `discriminated union variant ${name} lacks required scalar literal discriminator ${discriminator}`,
      );
    }
    let values;
    if (tag.type.kind === "literal" && isScalarLiteral(tag.type.value)) {
      values = [tag.type.value];
    } else if (
      tag.type.kind === "enum" &&
      Array.isArray(tag.type.values) &&
      tag.type.values.length > 0
    ) {
      values = tag.type.values;
    } else {
      throw new Error(
        `discriminated union variant ${name} lacks required scalar literal discriminator ${discriminator}`,
      );
    }
    for (const value of values) {
      if (!tags.includes(value)) tags.push(value);
    }
  }
  if (tags.length === 0) {
    throw new Error(`discriminated union variant ${name} has no object variants`);
  }
  return tags;
}

function checkUnionContract(contract, type, where) {
  fail(
    typeof type.discriminator === "string" && type.discriminator.length > 0,
    `${where}: union needs discriminator`,
  );
  const values = new Set();
  for (const variant of type.variants) {
    fail(variant.kind === "ref", `${where}: discriminated-union variants must be refs`);
    const target = contract.types[variant.name];
    fail(Boolean(target), `${where}: union variant ${variant.name} must exist`);
    const tags = variantTags(contract, variant.name, type.discriminator);
    for (const tag of tags) {
      const key = `${typeof tag}:${String(tag)}`;
      fail(!values.has(key), `${where}: duplicate discriminator ${JSON.stringify(tag)}`);
      values.add(key);
    }
  }
}

function checkFieldShape(type, where, checkType, checkDefault) {
  checkType(type.type, `${where}.${type.name}`);
  if (checkDefault) checkDefault(type, `${where}.${type.name}`);
}

function checkPlainUnionContract(contract, type, where, checkType) {
  fail(Array.isArray(type.variants) && type.variants.length > 0, `${where}: union needs variants`);
  for (const variant of type.variants) checkType(variant, `${where} variant`);
  if (type.extraFields !== undefined) {
    fail(Array.isArray(type.extraFields), `${where}: union extraFields must be an array`);
    const seen = new Set();
    for (const field of type.extraFields) {
      fail(Boolean(field.name) && !seen.has(field.name), `${where}: duplicate union field`);
      seen.add(field.name);
      checkFieldShape(field, where, checkType, (entry, fieldWhere) =>
        checkFieldDefault(contract, entry, fieldWhere),
      );
    }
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
        checkNumberType(type, where);
        return;
      case "boolean":
      case "unknown":
      case "json":
        return;
      case "literal":
        fail(isScalarLiteral(type.value), `${where}: literal must be a scalar value`);
        return;
      case "enum":
        checkEnumType(type, where);
        return;
      case "array":
        for (const key of ["minItems", "maxItems"]) {
          if (type[key] !== undefined) {
            fail(
              Number.isInteger(type[key]) && type[key] >= 0,
              `${where}: ${key} must be a non-negative integer`,
            );
          }
        }
        checkType(type.items, `${where}[]`);
        return;
      case "record":
        checkType(type.keys ?? { kind: "string" }, `${where} record key`);
        fail(
          (type.keys ?? { kind: "string" }).kind === "string",
          `${where}: record keys must be strings`,
        );
        checkType(type.values, `${where} record`);
        return;
      case "ref":
        fail(names.has(type.name), `${where}: unknown ref ${type.name}`);
        return;
      case "object":
        checkObjectContract(contract, type, where, checkType);
        return;
      case "discriminatedUnion":
        checkUnionContract(contract, type, where);
        return;
      case "union":
        checkPlainUnionContract(contract, type, where, checkType);
        return;
      default:
        throw new Error(`${where}: unknown type kind ${type.kind}`);
    }
  };
  for (const [name, type] of Object.entries(contract.types)) {
    fail(type && type.kind !== "pending", `${name}: unresolved contract type`);
    fail(
      ["object", "discriminatedUnion", "union", "enum", "literal"].includes(type.kind),
      `${name}: unsupported named type kind ${type.kind}`,
    );
    checkType(type, name);
  }
  for (const [message, ref] of Object.entries(contract.messages)) {
    const name = ref.$ref ?? ref.name;
    fail(
      (ref.kind === undefined || ref.kind === "ref") && typeof name === "string" && names.has(name),
      `message ${message}: must reference a type`,
    );
  }
}

function tsLiteralType(value) {
  if (typeof value === "string") return JSON.stringify(value);
  return String(value);
}

function tsFieldDeclaration(field) {
  const optional =
    field.optional && !Object.prototype.hasOwnProperty.call(field, "default") ? "?" : "";
  const nullable = field.nullable ? " | null" : "";
  return `${tsPropertyName(field.name)}${optional}: ${tsTypeOf(field.type)}${nullable};`;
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
    case "json":
      return "JsonValue";
    case "literal":
      return tsLiteralType(type.value);
    case "enum":
      return type.values.map((value) => JSON.stringify(value)).join(" | ");
    case "array":
      return `Array<${tsTypeOf(type.items)}>`;
    case "record":
      return `Record<string, ${tsTypeOf(type.values)}>`;
    case "ref":
      return type.name;
    case "union": {
      const variants = type.variants.map((variant) => tsTypeOf(variant)).join(" | ");
      if (!type.extraFields?.length) return variants;
      const extras = type.extraFields.map(tsFieldDeclaration).join(" ");
      return `(${variants}) & { ${extras} }`;
    }
    case "discriminatedUnion":
      return type.variants.map((variant) => variant.name).join(" | ");
    default:
      throw new Error(`unsupported TS type kind ${type.kind}`);
  }
}

function tsPropertyName(name) {
  return /^[A-Za-z_$][A-Za-z0-9_$]*$/.test(name) ? name : JSON.stringify(name);
}

function emitTsInterface(name, type, lines) {
  if (type.kind === "enum") {
    lines.push(
      `export type ${name} = ${type.values.map((value) => JSON.stringify(value)).join(" | ")};`,
    );
    return;
  }
  if (type.kind === "discriminatedUnion" || type.kind === "union") {
    const variants =
      type.kind === "union"
        ? type.variants.map((variant) =>
            variant.kind === "ref" ? variant.name : tsTypeOf(variant),
          )
        : type.variants.map((variant) => variant.name);
    if (type.kind === "union" && type.extraFields?.length) {
      lines.push(`export type ${name} = (${variants.join(" | ")}) & {`);
      for (const field of type.extraFields) lines.push(`  ${tsFieldDeclaration(field)}`);
      lines.push("};");
      return;
    }
    lines.push(`export type ${name} = ${variants.join(" | ")};`);
    return;
  }
  if (type.kind === "literal") {
    lines.push(`export type ${name} = ${tsLiteralType(type.value)};`);
    return;
  }
  if (type.kind !== "object") {
    lines.push(`export type ${name} = ${tsTypeOf(type)};`);
    return;
  }
  lines.push(`export interface ${name} {`);
  for (const field of type.fields) {
    lines.push(`  ${tsFieldDeclaration(field)}`);
  }
  if (type.unknownKeys === "passthrough") {
    lines.push("  [key: string]: unknown;");
  }
  if (type.unknownKeys === "catchall") {
    lines.push(`  [key: string]: ${tsTypeOf(type.catchall)} | undefined;`);
  }
  lines.push("}");
}

function unionVariantsFor(contract, type) {
  return type.variants.map((variant) => {
    const target = contract.types[variant.name];
    const field = target.fields?.find((entry) => entry.name === type.discriminator);
    const tags = variantTags(contract, variant.name, type.discriminator);
    void field;
    return { name: variant.name, tags };
  });
}

function tsFieldDescriptor(field) {
  return {
    name: field.name,
    type: field.type,
    ...(field.optional ? { optional: true } : {}),
    ...(field.nullable ? { nullable: true } : {}),
    ...(Object.prototype.hasOwnProperty.call(field, "default") ? { default: field.default } : {}),
  };
}

function tsDescriptorForType(contract, type) {
  if (type.kind === "discriminatedUnion") {
    return {
      kind: "discriminatedUnion",
      discriminator: type.discriminator,
      variants: unionVariantsFor(contract, type),
    };
  }
  if (type.kind === "union") {
    return {
      kind: "union",
      variants: type.variants,
      ...(type.extraFields?.length ? { extraFields: type.extraFields.map(tsFieldDescriptor) } : {}),
    };
  }
  if (type.kind === "object") {
    return {
      kind: "object",
      ...(type.unknownKeys ? { unknownKeys: type.unknownKeys } : {}),
      ...(type.unknownKeys === "catchall" ? { catchall: type.catchall } : {}),
      fields: type.fields.map(tsFieldDescriptor),
    };
  }
  if (type.kind === "enum") return { kind: "enum", values: [...type.values] };
  if (type.kind === "literal") return { kind: "literal", value: type.value };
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

function emitCommonTsTypes(lines) {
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
  lines.push(
    "export type JsonValue = string | number | boolean | null | JsonValue[] | { [key: string]: JsonValue };",
  );
  lines.push("");
  lines.push("export interface __StringSchema {");
  lines.push('  kind: "string";');
  lines.push("  trimmed?: boolean;");
  lines.push("  minLength?: number;");
  lines.push("  maxLength?: number;");
  lines.push("  pattern?: string;");
  lines.push("  patternFlags?: string;");
  lines.push('  format?: "guid";');
  lines.push("}");
  lines.push("export interface __NumberSchema {");
  lines.push('  kind: "number";');
  lines.push("  integer?: boolean;");
  lines.push("  minimum?: number;");
  lines.push("  maximum?: number;");
  lines.push("  exclusiveMinimum?: number;");
  lines.push("  exclusiveMaximum?: number;");
  lines.push("}");
  lines.push("export interface __BooleanSchema {");
  lines.push('  kind: "boolean";');
  lines.push("}");
  lines.push("export interface __UnknownSchema {");
  lines.push('  kind: "unknown";');
  lines.push("}");
  lines.push("export interface __JsonSchema {");
  lines.push('  kind: "json";');
  lines.push("}");
  lines.push("export interface __LiteralSchema {");
  lines.push('  kind: "literal";');
  lines.push("  value: string | number | boolean | null;");
  lines.push("}");
  lines.push("export interface __EnumSchema {");
  lines.push('  kind: "enum";');
  lines.push("  values: string[];");
  lines.push("}");
  lines.push("export interface __ArraySchema {");
  lines.push('  kind: "array";');
  lines.push("  items: __Schema;");
  lines.push("  minItems?: number;");
  lines.push("  maxItems?: number;");
  lines.push("}");
  lines.push("export interface __RecordSchema {");
  lines.push('  kind: "record";');
  lines.push("  keys: __Schema;");
  lines.push("  values: __Schema;");
  lines.push("}");
  lines.push("export interface __ReferenceSchema {");
  lines.push('  kind: "ref";');
  lines.push("  name: string;");
  lines.push("}");
  lines.push("export interface __UnionSchema {");
  lines.push('  kind: "union";');
  lines.push("  variants: __Schema[];");
  lines.push("  extraFields?: __FieldDescriptor[];");
  lines.push("}");
  lines.push(
    "export type __Schema = __StringSchema | __NumberSchema | __BooleanSchema | __UnknownSchema | __JsonSchema | __LiteralSchema | __EnumSchema | __ArraySchema | __RecordSchema | __ReferenceSchema | __UnionSchema;",
  );
  lines.push("export interface __FieldDescriptor {");
  lines.push("  name: string;");
  lines.push("  type: __Schema;");
  lines.push("  optional?: boolean;");
  lines.push("  nullable?: boolean;");
  lines.push("  default?: unknown;");
  lines.push("}");
  lines.push("export interface __ObjectType {");
  lines.push('  kind: "object";');
  lines.push('  unknownKeys?: "passthrough" | "strip" | "strict" | "catchall";');
  lines.push("  catchall?: __Schema;");
  lines.push("  fields: __FieldDescriptor[];");
  lines.push("}");
  lines.push("export interface __UnionVariantDescriptor {");
  lines.push("  name: string;");
  lines.push("  tags: Array<string | number | boolean | null>;");
  lines.push("}");
  lines.push("export interface __DiscriminatedUnionType {");
  lines.push('  kind: "discriminatedUnion";');
  lines.push("  discriminator: string;");
  lines.push("  variants: __UnionVariantDescriptor[];");
  lines.push("}");
  lines.push("export interface __PlainUnionType {");
  lines.push('  kind: "union";');
  lines.push("  variants: __Schema[];");
  lines.push("  extraFields?: __FieldDescriptor[];");
  lines.push("}");
  lines.push("export interface __EnumType {");
  lines.push('  kind: "enum";');
  lines.push("  values: string[];");
  lines.push("}");
  lines.push(
    "export type __NamedType = __ObjectType | __DiscriminatedUnionType | __PlainUnionType | __EnumType | __LiteralSchema;",
  );
  lines.push("export interface __ProtocolContract {");
  lines.push("  types: Record<string, __NamedType>;");
  lines.push("  messages: Record<string, string>;");
  lines.push("}");
  lines.push("");
}

function emitContractAndSchemas(contract, lines) {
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
}

function emitValidationRuntime(lines) {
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
    "const __guidPattern = /^([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})$/;",
  );
  lines.push("const __patternCache = new Map<string, RegExp>();");
  lines.push("function __patternRegex(pattern: string, flags: string | undefined): RegExp {");
  lines.push('  const key = pattern + String(flags ?? "");');
  lines.push("  let regex = __patternCache.get(key);");
  lines.push("  if (!regex) {");
  lines.push("    regex = new RegExp(pattern, flags);");
  lines.push("    __patternCache.set(key, regex);");
  lines.push("  }");
  lines.push("  return regex;");
  lines.push("}");
  lines.push("");
  lines.push(
    "function __validateString(value: unknown, schema: __StringSchema, path: __Path, issues: __Issue[]): string | undefined {",
  );
  lines.push('  if (typeof value !== "string") {');
  lines.push('    __pushIssue(issues, path, "invalid_type", "Expected string");');
  lines.push("    return undefined;");
  lines.push("  }");
  lines.push("  const output = schema.trimmed === true ? value.trim() : value;");
  lines.push("  if (schema.minLength !== undefined && output.length < schema.minLength) {");
  lines.push(
    '    __pushIssue(issues, path, "too_small", `Expected at least ${schema.minLength} character(s)`);',
  );
  lines.push("    return undefined;");
  lines.push("  }");
  lines.push("  if (schema.maxLength !== undefined && output.length > schema.maxLength) {");
  lines.push(
    '    __pushIssue(issues, path, "too_big", `Expected at most ${schema.maxLength} character(s)`);',
  );
  lines.push("    return undefined;");
  lines.push("  }");
  lines.push('  if (schema.format === "guid" && !__guidPattern.test(output)) {');
  lines.push('    __pushIssue(issues, path, "invalid_format", "Invalid GUID");');
  lines.push("    return undefined;");
  lines.push("  }");
  lines.push("  if (schema.pattern !== undefined) {");
  lines.push("    const regex = __patternRegex(schema.pattern, schema.patternFlags);");
  lines.push("    if (!regex.test(output)) {");
  lines.push(
    '      __pushIssue(issues, path, "invalid_format", `String does not match pattern ${schema.pattern}`);',
  );
  lines.push("      return undefined;");
  lines.push("    }");
  lines.push("  }");
  lines.push("  return output;");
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
  lines.push("  if (schema.integer === true && !Number.isSafeInteger(value)) {");
  lines.push('    __pushIssue(issues, path, "invalid_type", "Expected integer");');
  lines.push("    valid = false;");
  lines.push("  }");
  lines.push("  if (schema.minimum !== undefined && value < schema.minimum) {");
  lines.push('    __pushIssue(issues, path, "too_small", `Expected number >= ${schema.minimum}`);');
  lines.push("    valid = false;");
  lines.push("  }");
  lines.push("  if (schema.maximum !== undefined && value > schema.maximum) {");
  lines.push('    __pushIssue(issues, path, "too_big", `Expected number <= ${schema.maximum}`);');
  lines.push("    valid = false;");
  lines.push("  }");
  lines.push("  if (schema.exclusiveMinimum !== undefined && value <= schema.exclusiveMinimum) {");
  lines.push(
    '    __pushIssue(issues, path, "too_small", `Expected number > ${schema.exclusiveMinimum}`);',
  );
  lines.push("    valid = false;");
  lines.push("  }");
  lines.push("  if (schema.exclusiveMaximum !== undefined && value >= schema.exclusiveMaximum) {");
  lines.push(
    '    __pushIssue(issues, path, "too_big", `Expected number < ${schema.exclusiveMaximum}`);',
  );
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
    "function __validateLiteral(value: unknown, schema: __LiteralSchema, path: __Path, issues: __Issue[]): unknown {",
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
  lines.push("function __checkJsonValue(value: unknown, path: __Path, issues: __Issue[]): void {");
  lines.push("  if (value === null) return;");
  lines.push('  if (typeof value === "string" || typeof value === "boolean") return;');
  lines.push('  if (typeof value === "number") {');
  lines.push("    if (Number.isFinite(value)) return;");
  lines.push('    __pushIssue(issues, path, "invalid_type", "Expected JSON value");');
  lines.push("    return;");
  lines.push("  }");
  lines.push("  if (Array.isArray(value)) {");
  lines.push("    for (let index = 0; index < value.length; index++) {");
  lines.push("      __checkJsonValue(value[index], path.concat(index), issues);");
  lines.push("    }");
  lines.push("    return;");
  lines.push("  }");
  lines.push("  if (__isRecord(value)) {");
  lines.push("    for (const key of Object.keys(value)) {");
  lines.push("      __checkJsonValue(value[key], path.concat(key), issues);");
  lines.push("    }");
  lines.push("    return;");
  lines.push("  }");
  lines.push('  __pushIssue(issues, path, "invalid_type", "Expected JSON value");');
  lines.push("}");
  lines.push("function __validateJson(value: unknown, path: __Path, issues: __Issue[]): unknown {");
  lines.push("  const before = issues.length;");
  lines.push("  __checkJsonValue(value, path, issues);");
  lines.push("  return issues.length === before ? value : undefined;");
  lines.push("}");
  lines.push("");
  lines.push(
    "function __validateArray(value: unknown, schema: __ArraySchema, contract: __ProtocolContract, path: __Path, issues: __Issue[]): unknown[] | undefined {",
  );
  lines.push("  if (!Array.isArray(value)) {");
  lines.push('    __pushIssue(issues, path, "invalid_type", "Expected array");');
  lines.push("    return undefined;");
  lines.push("  }");
  lines.push("  if (schema.minItems !== undefined && value.length < schema.minItems) {");
  lines.push(
    '    __pushIssue(issues, path, "too_small", `Expected array with at least ${schema.minItems} item(s)`);',
  );
  lines.push("  }");
  lines.push("  if (schema.maxItems !== undefined && value.length > schema.maxItems) {");
  lines.push(
    '    __pushIssue(issues, path, "too_big", `Expected array with at most ${schema.maxItems} item(s)`);',
  );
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
  lines.push("    const keyPath = path.concat(key);");
  lines.push("    const keyIssues: __Issue[] = [];");
  lines.push("    __validateValue(key, schema.keys, contract, keyPath, keyIssues);");
  lines.push("    if (keyIssues.length > 0) {");
  lines.push('      __pushIssue(issues, keyPath, "invalid_key", "Invalid key in record");');
  lines.push("      continue;");
  lines.push("    }");
  lines.push("    const before = issues.length;");
  lines.push(
    "    const item = __validateValue(value[key], schema.values, contract, keyPath, issues);",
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
  lines.push('  const hasDefault = Object.prototype.hasOwnProperty.call(field, "default");');
  lines.push("  if (value === undefined) {");
  lines.push("    if (hasDefault) {");
  lines.push("      output[field.name] = field.default;");
  lines.push("      return;");
  lines.push("    }");
  lines.push("    if (field.optional === true) return;");
  lines.push(
    '    if (field.type.kind === "union" && field.type.extraFields && field.type.extraFields.length > 0) {',
  );
  lines.push("      __validateValue(value, field.type, contract, fieldPath, issues);");
  lines.push("      return;");
  lines.push("    }");
  lines.push('    __pushIssue(issues, fieldPath, "invalid_type", "Required field is missing");');
  lines.push("    return;");
  lines.push("  }");
  lines.push("  if (value === null) {");
  lines.push("    if (field.nullable === true) {");
  lines.push("      output[field.name] = null;");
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
  lines.push("  const fieldNames = new Set(schema.fields.map((field) => field.name));");
  lines.push('  if (schema.unknownKeys === "strict") {');
  lines.push("    const unknown = Object.keys(value).filter((key) => !fieldNames.has(key));");
  lines.push("    if (unknown.length > 0) {");
  lines.push("      __pushIssue(");
  lines.push("        issues,");
  lines.push("        path,");
  lines.push('        "unrecognized_keys",');
  lines.push(
    '        `Unrecognized key: ${unknown.map((key) => JSON.stringify(key)).join(", ")}`,',
  );
  lines.push("      );");
  lines.push("    }");
  lines.push('  } else if (schema.unknownKeys === "catchall" && schema.catchall) {');
  lines.push("    for (const key of Object.keys(value)) {");
  lines.push("      if (fieldNames.has(key)) continue;");
  lines.push("      const before = issues.length;");
  lines.push(
    "      const parsed = __validateValue(value[key], schema.catchall, contract, path.concat(key), issues);",
  );
  lines.push("      if (issues.length === before) output[key] = parsed;");
  lines.push("    }");
  lines.push("  }");
  lines.push("  for (const field of schema.fields) {");
  lines.push("    __validateField(value, output, field, contract, path, issues);");
  lines.push("  }");
  lines.push("  return output;");
  lines.push("}");
  lines.push("");
  lines.push(
    "function __validateDiscriminatedUnion(value: unknown, schema: __DiscriminatedUnionType, contract: __ProtocolContract, path: __Path, issues: __Issue[]): unknown {",
  );
  lines.push("  if (!__isRecord(value)) {");
  lines.push('    __pushIssue(issues, path, "invalid_type", "Expected object");');
  lines.push("    return undefined;");
  lines.push("  }");
  lines.push("  const discriminator = value[schema.discriminator];");
  lines.push("  for (const variant of schema.variants) {");
  lines.push("    if (variant.tags.some((tag) => discriminator === tag)) {");
  lines.push("      return __validateNamed(value, variant.name, contract, path, issues);");
  lines.push("    }");
  lines.push("  }");
  lines.push(
    '  const expected = schema.variants.flatMap((variant) => variant.tags).map((tag) => JSON.stringify(tag)).join(" | ");',
  );
  lines.push(
    '  __pushIssue(issues, path.concat(schema.discriminator), "invalid_value", `Invalid discriminator value. Expected ${expected}`);',
  );
  lines.push("  return undefined;");
  lines.push("}");
  lines.push("");
  lines.push(
    "function __validatePlainUnion(value: unknown, schema: __PlainUnionType, contract: __ProtocolContract, path: __Path, issues: __Issue[]): unknown {",
  );
  lines.push("  let output: unknown = undefined;");
  lines.push("  let matched = false;");
  lines.push("  for (const variant of schema.variants) {");
  lines.push("    const trial: __Issue[] = [];");
  lines.push("    const parsed = __validateValue(value, variant, contract, path, trial);");
  lines.push("    if (trial.length === 0) {");
  lines.push("      output = parsed;");
  lines.push("      matched = true;");
  lines.push("      break;");
  lines.push("    }");
  lines.push("  }");
  lines.push('  if (!matched) __pushIssue(issues, path, "invalid_union", "Invalid input");');
  lines.push("  if (schema.extraFields && schema.extraFields.length > 0) {");
  lines.push("    if (!__isRecord(value)) {");
  lines.push('      __pushIssue(issues, path, "invalid_type", "Expected object");');
  lines.push("    } else {");
  lines.push("      const extraOutput: Record<string, unknown> = {};");
  lines.push("      for (const field of schema.extraFields) {");
  lines.push("        __validateField(value, extraOutput, field, contract, path, issues);");
  lines.push("      }");
  lines.push("      if (__isRecord(output)) {");
  lines.push("        for (const key of Object.keys(extraOutput)) output[key] = extraOutput[key];");
  lines.push("      }");
  lines.push("    }");
  lines.push("  }");
  lines.push("  return output;");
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
    '  if (schema.kind === "discriminatedUnion") return __validateDiscriminatedUnion(value, schema, contract, path, issues);',
  );
  lines.push(
    '  if (schema.kind === "union") return __validatePlainUnion(value, schema, contract, path, issues);',
  );
  lines.push('  if (schema.kind === "enum") return __validateEnum(value, schema, path, issues);');
  lines.push(
    '  if (schema.kind === "literal") return __validateLiteral(value, schema, path, issues);',
  );
  lines.push('  throw new Error("Unknown generated named schema kind");');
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
  lines.push('    case "json":');
  lines.push("      return __validateJson(value, path, issues);");
  lines.push('    case "literal":');
  lines.push("      return __validateLiteral(value, schema, path, issues);");
  lines.push('    case "enum":');
  lines.push("      return __validateEnum(value, schema, path, issues);");
  lines.push('    case "array":');
  lines.push("      return __validateArray(value, schema, contract, path, issues);");
  lines.push('    case "record":');
  lines.push("      return __validateRecord(value, schema, contract, path, issues);");
  lines.push('    case "union":');
  lines.push("      return __validatePlainUnion(value, schema, contract, path, issues);");
  lines.push('    case "ref":');
  lines.push("      return __validateNamed(value, schema.name, contract, path, issues);");
  lines.push("    default:");
  lines.push('      throw new Error("Unknown generated schema kind");');
  lines.push("  }");
  lines.push("}");
  lines.push("");
  lines.push(
    "export function __safeParse<T>(contract: __ProtocolContract, message: string, input: unknown): ValidationResult<T> {",
  );
  lines.push("  const rootName = contract.messages[message];");
  lines.push("  if (!rootName) throw new Error(`Unknown generated protocol message: ${message}`);");
  lines.push("  const issues: __Issue[] = [];");
  lines.push("  const data = __validateNamed(input, rootName, contract, [], issues);");
  lines.push("  if (issues.length > 0) return { success: false, error: { issues } };");
  lines.push("  return { success: true, data: __cast<T>(data) };");
  lines.push("}");
  lines.push("");
}

export function generateSharedTypeScript(sharedTypes, metadata) {
  const lines = [];
  lines.push(
    `// AUTO-GENERATED by scripts/generate-protocol-domain.mjs from ${metadata.source}. DO NOT EDIT.`,
  );
  lines.push(
    "// The canonical Zod schemas remain the authoring source; this file is derived output.",
  );
  lines.push("");
  emitCommonTsTypes(lines);
  for (const [name, type] of Object.entries(sharedTypes)) {
    emitTsInterface(name, type, lines);
    lines.push("");
  }
  emitValidationRuntime(lines);
  return lines.join("\n");
}

export function generateDomainTypeScript(contract, metadata, sharedTypeNames) {
  const lines = [];
  lines.push(
    `// AUTO-GENERATED by scripts/generate-protocol-domain.mjs from ${metadata.source}. DO NOT EDIT.`,
  );
  lines.push(
    "// The canonical Zod schemas remain the authoring source; this file is derived output.",
  );
  lines.push("");
  const sharedDomainNames = Object.keys(contract.types).filter((name) => sharedTypeNames.has(name));
  const bodyLines = [];
  for (const [name, type] of Object.entries(contract.types)) {
    if (sharedTypeNames.has(name)) continue;
    emitTsInterface(name, type, bodyLines);
    bodyLines.push("");
  }
  emitContractAndSchemas(contract, bodyLines);
  const body = bodyLines.join("\n");
  const candidateImports = [
    "__Issue",
    "__Path",
    "ValidationResult",
    "JsonValue",
    ...sharedDomainNames,
  ];
  const usedTypeImports = candidateImports.filter((name) => new RegExp(`\\b${name}\\b`).test(body));
  const typeImports = [...new Set(["__ProtocolContract", ...usedTypeImports])].sort();
  const reexportTypes = [
    ...new Set(["__Issue", "__Path", "ValidationResult", "JsonValue", ...sharedDomainNames]),
  ].sort();
  lines.push('import { ValidationError, __safeParse } from "./shared.gen.js";');
  lines.push(`import type { ${typeImports.join(", ")} } from "./shared.gen.js";`);
  lines.push(`export type { ${reexportTypes.join(", ")} } from "./shared.gen.js";`);
  lines.push("export { ValidationError };");
  lines.push("");
  lines.push(...bodyLines);
  return lines.join("\n");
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
  emitCommonTsTypes(lines);
  for (const [name, type] of Object.entries(contract.types)) {
    emitTsInterface(name, type, lines);
    lines.push("");
  }
  emitContractAndSchemas(contract, lines);
  emitValidationRuntime(lines);
  return lines.join("\n");
}

function goName(name) {
  if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(name)) {
    const parts = name.split(/[^A-Za-z0-9]+/).filter(Boolean);
    const joined = parts.map((part) => part.charAt(0).toUpperCase() + part.slice(1)).join("");
    return joined || "Field";
  }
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

function goLiteralBase(value) {
  if (typeof value === "string") return "string";
  if (typeof value === "boolean") return "bool";
  if (typeof value === "number") return Number.isInteger(value) ? "int" : "float64";
  return "any";
}

function goBaseType(contract, type) {
  switch (type.kind) {
    case "string":
      return "string";
    case "number":
      return type.integer ? "int" : "float64";
    case "boolean":
      return "bool";
    case "unknown":
    case "json":
    case "union":
      return "any";
    case "literal":
      return goLiteralBase(type.value);
    case "enum":
      return "string";
    case "array": {
      const item = goBaseType(contract, type.items);
      return `[]${item}`;
    }
    case "record": {
      const value = goBaseType(contract, type.values);
      return `map[string]${value}`;
    }
    case "ref": {
      const target = contract.types[type.name];
      if (!target) throw new Error(`unknown Go ref ${type.name}`);
      if (target.kind === "union" || target.kind === "json" || target.kind === "unknown") {
        return "any";
      }
      return type.name;
    }
    default:
      throw new Error(`unsupported Go type kind ${type.kind}`);
  }
}

function hasDefault(field) {
  return Object.prototype.hasOwnProperty.call(field, "default");
}

function goTypeOf(contract, type, field) {
  const base = goBaseType(contract, type);
  if (!field) return base;
  if (base === "any") return "any";
  if (field.nullable && type.kind !== "unknown") return `Nullable[${base}]`;
  if (field.optional || hasDefault(field)) return `*${base}`;
  return base;
}

function goTag(field) {
  const optional = field.optional || hasDefault(field);
  if (optional && field.nullable) return `\`json:"${field.name},omitzero"\``;
  return optional ? `\`json:"${field.name},omitempty"\`` : `\`json:"${field.name}"\``;
}

function leafObjectFields(contract, name, seen = new Set()) {
  if (seen.has(name)) return [];
  seen.add(name);
  const target = contract.types[name];
  if (!target) throw new Error(`unknown union variant ${name}`);
  if (target.kind === "object") return [target.fields];
  if (target.kind === "discriminatedUnion" || target.kind === "union") {
    const out = [];
    for (const variant of target.variants) {
      if (variant.kind === "ref") out.push(...leafObjectFields(contract, variant.name, seen));
    }
    return out;
  }
  return [];
}

function goUnionFields(name, type, contract) {
  const leaves = [];
  for (const variant of type.variants) {
    leaves.push(...leafObjectFields(contract, variant.name));
  }
  if (leaves.length === 0) throw new Error(`Go union ${name}: no object variants`);
  const fieldOrder = [];
  const occurrences = new Map();
  for (const leaf of leaves) {
    for (const field of leaf) {
      if (!occurrences.has(field.name)) {
        fieldOrder.push(field.name);
        occurrences.set(field.name, []);
      }
      occurrences.get(field.name).push(field);
    }
  }
  const merged = [];
  for (const fieldName of fieldOrder) {
    const fields = occurrences.get(fieldName);
    const presentInAll = fields.length === leaves.length;
    const first = fields[0];
    const common =
      presentInAll &&
      leaves.every((leaf, index) => {
        const field = leaf.find((entry) => entry.name === fieldName);
        return (
          field &&
          !field.optional &&
          !hasDefault(field) &&
          !field.nullable &&
          isStringLikeType(contract, field.type) &&
          fields.length === leaves.length &&
          index < fields.length
        );
      }) &&
      fields.every((field) => isStringLikeType(contract, field.type));
    if (common) {
      merged.push({ field: { ...first, optional: false, default: undefined }, goType: "string" });
      continue;
    }
    const bases = new Set();
    let hasNull = false;
    let hasUnknown = false;
    for (const field of fields) {
      if (field.type.kind === "literal" && field.type.value === null) {
        hasNull = true;
      }
      const base = goBaseType(contract, field.type);
      if (base === "any") hasUnknown = true;
      else bases.add(base);
    }
    void hasNull;
    let goTypeBase = "any";
    if (!hasUnknown && bases.size === 1) goTypeBase = [...bases][0];
    const goType = goTypeBase === "any" ? "any" : `Nullable[${goTypeBase}]`;
    merged.push({
      field: { ...first, optional: true, default: undefined, nullable: true },
      goType,
    });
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

export function generateGoContract(contract, packageName, metadata) {
  const lines = [];
  lines.push(
    `// Code generated by scripts/generate-protocol-domain.mjs from ${metadata.source}. DO NOT EDIT.`,
  );
  lines.push("");
  lines.push(`package ${packageName}`);
  lines.push("");
  lines.push(
    "// protocolContractJSON embeds the single generated structural contract consumed by validate.go.",
  );
  lines.push(`const protocolContractJSON = ${JSON.stringify(JSON.stringify(contract))}`);
  lines.push("");
  const formatted = spawnSync("gofmt", [], { input: lines.join("\n"), encoding: "utf8" });
  if (formatted.status !== 0) throw new Error(`gofmt failed: ${formatted.stderr}`);
  return formatted.stdout;
}

export function generateGo(contract, packageName, metadata, options = {}) {
  const onlyTypes = options.onlyTypes ?? null;
  const lines = [];
  lines.push(
    `// Code generated by scripts/generate-protocol-domain.mjs from ${metadata.source}. DO NOT EDIT.`,
  );
  lines.push("");
  lines.push(`package ${packageName}`);
  lines.push("");
  for (const [name, type] of Object.entries(contract.types)) {
    if (onlyTypes && !onlyTypes.has(name)) continue;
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
        const fieldName = goName(field.name);
        if (goType === "any") {
          lines.push(`\t${fieldName} any \`json:"${field.name},omitempty"\``);
        } else {
          lines.push(`\t${fieldName} ${goType} ${goTag(field)}`);
        }
      }
      lines.push("}");
      lines.push("");
    } else if (type.kind === "object") {
      lines.push(`type ${name} struct {`);
      for (const field of type.fields) {
        lines.push(
          `\t${goName(field.name)} ${goTypeOf(contract, field.type, field)} ${goTag(field)}`,
        );
      }
      lines.push("}");
      lines.push("");
    } else if (type.kind === "union") {
      lines.push(`type ${name} any`);
      lines.push("");
    } else if (type.kind === "literal") {
      const base = goLiteralBase(type.value);
      lines.push(`type ${name} ${base}`);
      lines.push("");
    } else if (type.kind === "json" || type.kind === "unknown") {
      lines.push(`type ${name} any`);
      lines.push("");
    } else {
      lines.push(`type ${name} ${goTypeOf(contract, type, null)}`);
      lines.push("");
    }
  }
  const formatted = spawnSync("gofmt", [], { input: lines.join("\n"), encoding: "utf8" });
  if (formatted.status !== 0) throw new Error(`gofmt failed: ${formatted.stderr}`);
  return formatted.stdout;
}
