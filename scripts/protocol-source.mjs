/* eslint-disable complexity, max-depth -- TypeScript AST schema evaluator mirrors schema constructors and chain methods. */
// Protocol schema discovery for the protocol parity audits, built on the TypeScript compiler AST.
// The audits resolve imports, re-exports, object spreads, factories, chained schema calls, and
// schemaRef payloads across every non-test module under `web/src/protocol`.

import fs from "node:fs";
import path from "node:path";
import ts from "typescript";

const SOURCE_EXTENSIONS = [".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"];
const EMITTED_TO_SOURCE = {
  ".js": [".ts", ".tsx", ".js", ".jsx"],
  ".jsx": [".tsx", ".jsx"],
  ".mjs": [".mts", ".mjs"],
  ".cjs": [".cts", ".cjs"],
};

function normalizeFile(file) {
  return file.replaceAll("\\", "/");
}

export function isProtocolModuleFile(file) {
  const normalized = normalizeFile(file);
  return (
    /\.(?:ts|tsx|mts|cts|js|jsx|mjs|cjs)$/.test(normalized) &&
    !/\.(?:test|spec)\./.test(normalized) &&
    !normalized.includes("/generated/") &&
    !normalized.includes("/codegen/") &&
    !normalized.includes("/validation/")
  );
}

export function listProtocolFiles(root) {
  const protocolRoot = path.join(root, "web/src/protocol");
  const out = [];
  const walk = (dir) => {
    if (!fs.existsSync(dir)) return;
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
      const full = path.join(dir, entry.name);
      if (entry.isDirectory()) {
        if (["generated", "codegen", "validation", "node_modules"].includes(entry.name)) continue;
        walk(full);
      } else if (isProtocolModuleFile(full)) {
        out.push(normalizeFile(path.relative(root, full)));
      }
    }
  };
  walk(protocolRoot);
  return out.sort();
}

function scriptKindFor(file) {
  if (file.endsWith(".tsx") || file.endsWith(".jsx")) return ts.ScriptKind.TSX;
  if (file.endsWith(".js") || file.endsWith(".mjs") || file.endsWith(".cjs"))
    return ts.ScriptKind.JSX;
  return ts.ScriptKind.TS;
}

function unwrapExpression(node) {
  let current = node;
  while (current) {
    if (
      ts.isParenthesizedExpression(current) ||
      ts.isAsExpression(current) ||
      ts.isSatisfiesExpression(current) ||
      ts.isNonNullExpression(current) ||
      ts.isTypeAssertionExpression(current)
    ) {
      current = current.expression;
      continue;
    }
    break;
  }
  return current;
}

function hasModifier(node, kind) {
  return node.modifiers?.some((modifier) => modifier.kind === kind) ?? false;
}

function parameterNames(parameters) {
  return parameters.map((param) => (ts.isIdentifier(param.name) ? param.name.text : null));
}

function propertyNameText(name, mod, env, seen) {
  if (ts.isIdentifier(name) || ts.isStringLiteral(name) || ts.isNumericLiteral(name)) {
    return name.text;
  }
  if (ts.isComputedPropertyName(name)) {
    const value = literalValue(evalExpression(mod, name.expression, env, seen), mod, env, seen);
    if (typeof value === "string" || typeof value === "number") return String(value);
  }
  return null;
}

function parseImportDeclaration(statement, mod) {
  const specifier = ts.isStringLiteral(statement.moduleSpecifier)
    ? statement.moduleSpecifier.text
    : null;
  if (specifier) addSpecifier(mod, specifier);
  const clause = statement.importClause;
  if (!clause || !specifier || clause.isTypeOnly) return;
  if (clause.name) {
    mod.imports.set(clause.name.text, { specifier, importedName: "default" });
  }
  const bindings = clause.namedBindings;
  if (!bindings) return;
  if (ts.isNamedImports(bindings)) {
    for (const element of bindings.elements) {
      if (element.isTypeOnly) continue;
      const importedName = element.propertyName?.text ?? element.name.text;
      mod.imports.set(element.name.text, { specifier, importedName });
    }
    return;
  }
  if (ts.isNamespaceImport(bindings)) {
    mod.namespaceImports.set(bindings.name.text, { specifier });
  }
}

function addSpecifier(mod, specifier) {
  if (!mod.specifiers.includes(specifier)) mod.specifiers.push(specifier);
}

function parseExportDeclaration(statement, mod) {
  const moduleSpecifier = statement.moduleSpecifier;
  const specifier =
    moduleSpecifier && ts.isStringLiteral(moduleSpecifier) ? moduleSpecifier.text : null;
  if (specifier) addSpecifier(mod, specifier);
  if (statement.isTypeOnly) return;
  const clause = statement.exportClause;
  if (!clause) {
    if (specifier) mod.wildcardExports.push(specifier);
    return;
  }
  if (ts.isNamedExports(clause)) {
    for (const element of clause.elements) {
      if (element.isTypeOnly) continue;
      const importedName = element.propertyName?.text ?? element.name.text;
      const exportedName = element.name.text;
      if (specifier) {
        mod.reExports.push({ exportedName, importedName, specifier });
      } else {
        mod.localExports.set(exportedName, importedName);
      }
    }
    return;
  }
  if (ts.isNamespaceExport(clause) && specifier) {
    mod.namespaceExports.set(clause.name.text, specifier);
  }
}

function functionDeclarationOf(node, mod) {
  return {
    kind: "function",
    params: parameterNames(node.parameters),
    body: node.body,
    mod,
  };
}

function parseVariableStatement(statement, mod, exported) {
  for (const declaration of statement.declarationList.declarations) {
    if (!ts.isIdentifier(declaration.name) || !declaration.initializer) continue;
    const name = declaration.name.text;
    const init = unwrapExpression(declaration.initializer);
    if (ts.isArrowFunction(init) || ts.isFunctionExpression(init)) {
      mod.declarations.set(name, functionDeclarationOf(init, mod));
    } else {
      mod.declarations.set(name, { kind: "const", init, mod });
    }
    if (exported) mod.localExports.set(name, name);
  }
}

function parseFunctionDeclaration(statement, mod, exported) {
  if (!statement.name || !statement.body) return;
  const name = statement.name.text;
  const declaration = functionDeclarationOf(statement, mod);
  mod.declarations.set(name, declaration);
  if (exported) mod.localExports.set(name, name);
  if (hasModifier(statement, ts.SyntaxKind.DefaultKeyword)) {
    mod.declarations.set("default", declaration);
    mod.localExports.set("default", "default");
  }
}

function parseModule(file, source) {
  const sourceFile = ts.createSourceFile(
    file,
    source,
    ts.ScriptTarget.Latest,
    true,
    scriptKindFor(file),
  );
  const mod = {
    file,
    imports: new Map(),
    namespaceImports: new Map(),
    namespaceExports: new Map(),
    reExports: [],
    wildcardExports: [],
    localExports: new Map(),
    declarations: new Map(),
    specifiers: [],
  };
  for (const statement of sourceFile.statements) {
    if (ts.isImportDeclaration(statement)) {
      parseImportDeclaration(statement, mod);
      continue;
    }
    if (ts.isExportDeclaration(statement)) {
      parseExportDeclaration(statement, mod);
      continue;
    }
    if (ts.isExportAssignment(statement) && !statement.isExportEquals) {
      const init = unwrapExpression(statement.expression);
      mod.declarations.set("default", { kind: "const", init, mod });
      mod.localExports.set("default", "default");
      continue;
    }
    const exported =
      hasModifier(statement, ts.SyntaxKind.ExportKeyword) &&
      !hasModifier(statement, ts.SyntaxKind.DeclareKeyword);
    if (ts.isVariableStatement(statement)) {
      if (!hasModifier(statement, ts.SyntaxKind.DeclareKeyword)) {
        parseVariableStatement(statement, mod, exported);
      }
      continue;
    }
    if (ts.isFunctionDeclaration(statement)) {
      parseFunctionDeclaration(statement, mod, exported);
    }
  }
  return mod;
}

function resolveSpecifier(fromFile, specifier, fileSet) {
  if (typeof specifier !== "string") return null;
  let base = null;
  if (specifier.startsWith("@/")) {
    base = path.posix.normalize(`web/src/${specifier.slice(2)}`);
  } else if (specifier.startsWith("./") || specifier.startsWith("../")) {
    base = path.posix.normalize(path.posix.join(path.posix.dirname(fromFile), specifier));
  } else if (specifier.startsWith("web/")) {
    base = path.posix.normalize(specifier);
  }
  if (!base) return null;
  const attempts = [base];
  const ext = path.posix.extname(base).toLowerCase();
  const replacements = EMITTED_TO_SOURCE[ext];
  if (replacements) {
    const stem = base.slice(0, -ext.length);
    for (const replacement of replacements) attempts.push(stem + replacement);
    attempts.push(stem);
  }
  for (const sourceExt of SOURCE_EXTENSIONS) attempts.push(base + sourceExt);
  for (const sourceExt of SOURCE_EXTENSIONS) attempts.push(`${base}/index${sourceExt}`);
  return attempts.find((candidate) => fileSet.has(candidate)) ?? null;
}

function cloneNode(node, patch = {}) {
  return {
    ...node,
    ...patch,
    optional: patch.optional !== undefined ? patch.optional : node.optional,
    nullable: patch.nullable !== undefined ? patch.nullable : node.nullable,
    hasDefault: patch.hasDefault !== undefined ? patch.hasDefault : node.hasDefault,
    defaultValue: "defaultValue" in patch ? patch.defaultValue : node.defaultValue,
  };
}

function mergeFields(baseFields, extraFields, overwrite = true) {
  const out = [];
  const indexByName = new Map();
  for (const field of baseFields) {
    indexByName.set(field.name, out.length);
    out.push(field);
  }
  for (const field of extraFields) {
    if (overwrite && indexByName.has(field.name)) {
      out[indexByName.get(field.name)] = field;
    } else if (!indexByName.has(field.name)) {
      indexByName.set(field.name, out.length);
      out.push(field);
    }
  }
  return out;
}

function envKey(env) {
  if (!env.size) return "";
  return [...env.entries()]
    .map(([key, value]) => `${key}:${value.kind}:${String(value.value ?? value.name ?? "")}`)
    .sort()
    .join(",");
}

export function createProtocolProgram(fileSources) {
  const sources = new Map();
  for (const [file, source] of fileSources) sources.set(normalizeFile(file), source);
  const files = [...sources.keys()].sort();
  const fileSet = new Set(files);
  const modules = new Map();
  for (const file of files) {
    const mod = parseModule(file, sources.get(file));
    modules.set(file, mod);
  }
  for (const mod of modules.values()) {
    mod.importTargets = new Map();
    for (const [localName, binding] of mod.imports) {
      const target = resolveSpecifier(mod.file, binding.specifier, fileSet);
      if (target) mod.importTargets.set(localName, { ...binding, file: target });
    }
    mod.namespaceImportTargets = new Map();
    for (const [localName, binding] of mod.namespaceImports) {
      const target = resolveSpecifier(mod.file, binding.specifier, fileSet);
      if (target) mod.namespaceImportTargets.set(localName, target);
    }
    mod.namespaceExportTargets = new Map();
    for (const [exportName, specifier] of mod.namespaceExports) {
      const target = resolveSpecifier(mod.file, specifier, fileSet);
      if (target) mod.namespaceExportTargets.set(exportName, target);
    }
    mod.reExportTargets = mod.reExports
      .map((entry) => ({
        ...entry,
        file: resolveSpecifier(mod.file, entry.specifier, fileSet),
      }))
      .filter((entry) => entry.file);
    mod.wildcardTargets = mod.wildcardExports
      .map((specifier) => resolveSpecifier(mod.file, specifier, fileSet))
      .filter(Boolean);
  }

  const declarationCache = new Map();

  function getDeclaration(mod, name) {
    return mod?.declarations.get(name) ?? null;
  }

  function lookupExport(mod, name, visited = new Set()) {
    if (!mod) return null;
    const key = `${mod.file}#${name}`;
    if (visited.has(key)) return null;
    visited.add(key);
    if (mod.declarations.has(name)) return { mod, name };
    const localName = mod.localExports.get(name);
    if (localName) {
      if (mod.declarations.has(localName)) return { mod, name: localName };
      const imported = lookupImport(mod, localName, visited);
      if (imported) return imported;
    }
    for (const entry of mod.reExportTargets) {
      if (entry.exportedName === name) {
        const resolved = lookupExport(modules.get(entry.file), entry.importedName, visited);
        if (resolved) return resolved;
      }
    }
    for (const targetFile of mod.wildcardTargets) {
      const resolved = lookupExport(modules.get(targetFile), name, visited);
      if (resolved) return resolved;
    }
    if (mod.namespaceExportTargets.has(name)) {
      return { mod, name, namespaceTarget: mod.namespaceExportTargets.get(name) };
    }
    return null;
  }

  function lookupImport(mod, localName, visited = new Set()) {
    const binding = mod.importTargets.get(localName);
    if (!binding) return null;
    return lookupExport(modules.get(binding.file), binding.importedName, visited);
  }

  function resolveBinding(mod, name, visited = new Set()) {
    if (mod.declarations.has(name)) return { mod, name };
    const key = `${mod.file}#local:${name}`;
    if (visited.has(key)) return null;
    visited.add(key);
    if (mod.importTargets.has(name)) return lookupImport(mod, name, visited);
    if (mod.localExports.has(name)) {
      const localName = mod.localExports.get(name);
      if (mod.declarations.has(localName)) return { mod, name: localName };
      return lookupImport(mod, localName, visited);
    }
    return null;
  }

  function evalDeclaration(mod, name, env = new Map(), seen = new Set()) {
    const key = `${mod.file}#${name}#${envKey(env)}`;
    if (!env.size && declarationCache.has(key)) return declarationCache.get(key);
    if (seen.has(key)) return { kind: "unknown" };
    const decl = getDeclaration(mod, name);
    if (!decl) return { kind: "unknown" };
    if (decl.kind === "function") return { kind: "functionRef", decl, mod };
    const nextSeen = new Set(seen);
    nextSeen.add(key);
    const result = evalExpression(mod, decl.init, env, nextSeen);
    if (!env.size) declarationCache.set(key, result);
    return result;
  }

  function resolveNode(node, seen = new Set()) {
    if (!node) return { kind: "unknown" };
    if (node.kind !== "ref") return node;
    const key = `${node.mod.file}#${node.name}`;
    if (seen.has(key)) return cloneNode({ kind: "unknown" }, node);
    const nextSeen = new Set(seen);
    nextSeen.add(key);
    const decl = getDeclaration(node.mod, node.name);
    if (!decl) return cloneNode({ kind: "unknown" }, node);
    const evaluated =
      decl.kind === "function"
        ? { kind: "functionRef", decl, mod: node.mod }
        : evalDeclaration(node.mod, node.name, new Map(), nextSeen);
    const resolved = resolveNode(evaluated, nextSeen);
    const forwarded = {};
    for (const modifier of [
      "trimmed",
      "pattern",
      "patternFlags",
      "minLength",
      "maxLength",
      "minimum",
      "maximum",
      "exclusiveMinimum",
      "exclusiveMaximum",
      "integer",
      "minItems",
      "maxItems",
      "unknownKeys",
      "catchall",
    ]) {
      if (node[modifier] !== undefined) forwarded[modifier] = node[modifier];
    }
    return cloneNode(resolved, {
      ...forwarded,
      optional: Boolean(node.optional || resolved.optional),
      nullable: Boolean(node.nullable || resolved.nullable),
      hasDefault: Boolean(node.hasDefault || resolved.hasDefault),
      defaultValue: node.hasDefault ? node.defaultValue : resolved.defaultValue,
      unsupported: [...(resolved.unsupported ?? []), ...(node.unsupported ?? [])],
    });
  }

  function literalValue(node, mod, env, seen = new Set()) {
    const resolved = node?.kind === "ref" ? resolveNode(node, seen) : node;
    if (!resolved) return undefined;
    if (resolved.kind === "literal") return resolved.value;
    if (resolved.kind === "array") return arrayValues(resolved, mod, env, seen);
    return undefined;
  }

  function arrayValues(node, mod, env, seen) {
    const values = [];
    for (const item of node.items) {
      if (item.kind === "spread") {
        const spread = resolveNode(item.value, seen);
        if (spread.kind === "array") {
          const nested = arrayValues(spread, mod, env, seen);
          if (nested) values.push(...nested);
        }
        continue;
      }
      const value = literalValue(item, mod, env, seen);
      if (Array.isArray(value)) values.push(...value);
      else if (value !== undefined) values.push(value);
    }
    return values;
  }

  function evalIdentifier(mod, node, env) {
    const name = node.text;
    if (env.has(name)) return env.get(name);
    if (name === "undefined") return { kind: "literal", value: undefined };
    const binding = resolveBinding(mod, name);
    if (!binding) return { kind: "external", name };
    const decl = getDeclaration(binding.mod, binding.name);
    if (!decl) return { kind: "external", name };
    if (decl.kind === "function") return { kind: "functionRef", decl, mod: binding.mod };
    return { kind: "ref", mod: binding.mod, name: binding.name };
  }

  function evalArrayLiteral(mod, node, env, seen) {
    const items = [];
    for (const element of node.elements) {
      if (ts.isOmittedExpression(element)) continue;
      if (ts.isSpreadElement(element)) {
        items.push({
          kind: "spread",
          value: evalExpression(mod, element.expression, env, seen),
        });
      } else {
        items.push(evalExpression(mod, element, env, seen));
      }
    }
    return { kind: "array", items };
  }

  function evalObjectLiteral(mod, node, env, seen) {
    const fields = [];
    for (const property of node.properties) {
      if (ts.isSpreadAssignment(property)) {
        const resolved = resolveNode(evalExpression(mod, property.expression, env, seen), seen);
        if (resolved.kind === "object") {
          for (const field of resolved.fields) fields.push(field);
        }
        continue;
      }
      if (ts.isPropertyAssignment(property)) {
        const key = propertyNameText(property.name, mod, env, seen);
        if (key === null) continue;
        fields.push({
          name: key,
          schema: evalExpression(mod, property.initializer, env, seen),
        });
        continue;
      }
      if (ts.isShorthandPropertyAssignment(property)) {
        fields.push({
          name: property.name.text,
          schema: evalIdentifier(mod, property.name, env),
        });
      }
    }
    return { kind: "object", fields };
  }

  function evalFunctionReturn(mod, decl, env, seen) {
    if (!decl.body) return { kind: "unknown" };
    if (!ts.isBlock(decl.body)) return evalExpression(mod, decl.body, env, seen);
    for (const statement of decl.body.statements) {
      if (!ts.isReturnStatement(statement)) continue;
      if (!statement.expression) return { kind: "literal", value: undefined };
      return evalExpression(mod, statement.expression, env, seen);
    }
    return { kind: "unknown" };
  }

  function callFunction(fn, rawArgs, callerMod, callerEnv, seen) {
    const callEnv = new Map();
    fn.decl.params.forEach((param, index) => {
      if (!param) return;
      const arg = rawArgs[index];
      if (!arg) return;
      callEnv.set(param, evalExpression(callerMod, arg, callerEnv, seen));
    });
    return resolveNode(evalFunctionReturn(fn.mod, fn.decl, callEnv, seen), seen);
  }

  function evalZodCall(property, rawArgs, mod, env, seen) {
    const evalArg = (index) =>
      rawArgs[index] ? evalExpression(mod, rawArgs[index], env, seen) : null;
    if (property === "object") {
      if (!rawArgs[0]) return { kind: "object", fields: [] };
      const arg = resolveNode(evalArg(0), seen);
      if (arg.kind === "object") return arg;
      return { kind: "object", fields: [] };
    }
    if (property === "discriminatedUnion" || property === "union") {
      const arrayNode = property === "discriminatedUnion" ? rawArgs[1] : rawArgs[0];
      const variants = [];
      const variantNames = [];
      const variantRefs = [];
      if (arrayNode) {
        const arrayValue = resolveNode(evalExpression(mod, arrayNode, env, seen), seen);
        if (arrayValue.kind === "array") {
          for (const item of arrayValue.items) {
            if (item.kind === "spread") continue;
            const resolved = resolveNode(item, seen);
            if (resolved.kind !== "unknown") {
              variants.push(resolved);
              variantNames.push(item.kind === "ref" ? item.name : null);
              variantRefs.push(item.kind === "ref" ? { mod: item.mod, name: item.name } : null);
            }
          }
        }
      }
      const union = { kind: "union", variants };
      if (property === "discriminatedUnion") {
        union.variantNames = variantNames;
        union.variantRefs = variantRefs;
        if (rawArgs[0]) {
          const discriminator = literalValue(resolveNode(evalArg(0), seen), mod, env, seen);
          if (
            typeof discriminator === "string" ||
            typeof discriminator === "number" ||
            typeof discriminator === "boolean"
          ) {
            union.discriminator = discriminator;
          }
        }
      }
      return union;
    }
    if (property === "intersection") {
      return { kind: "intersection", left: evalArg(0), right: evalArg(1) };
    }
    if (property === "array") return { kind: "array", item: evalArg(0) };
    if (property === "record") {
      const hasKeySchema = rawArgs.length > 1;
      const key = hasKeySchema ? resolveNode(evalArg(0), seen) : { kind: "string" };
      const values = resolveNode(
        (hasKeySchema ? rawArgs[1] : rawArgs[0]) ? evalArg(hasKeySchema ? 1 : 0) : null,
        seen,
      );
      return { kind: "record", key, values: values ?? { kind: "unknown" } };
    }
    if (property === "enum") {
      const resolved = rawArgs[0] ? resolveNode(evalArg(0), seen) : null;
      let values = [];
      if (resolved?.kind === "array") values = arrayValues(resolved, mod, env, seen);
      else if (resolved?.kind === "enum") values = resolved.values;
      return { kind: "enum", values: values.filter((value) => typeof value === "string") };
    }
    if (property === "literal") {
      const value = rawArgs[0] ? literalValue(evalArg(0), mod, env, seen) : undefined;
      return { kind: "literal", value };
    }
    if (property === "preprocess") return evalArg(1) ?? { kind: "unknown" };
    if (property === "lazy") {
      const arg = rawArgs[0] ? unwrapExpression(rawArgs[0]) : null;
      if (arg && (ts.isArrowFunction(arg) || ts.isFunctionExpression(arg))) {
        return evalFunctionReturn(
          mod,
          { params: parameterNames(arg.parameters), body: arg.body },
          env,
          seen,
        );
      }
      return { kind: "unknown" };
    }
    return { kind: property };
  }

  function objectKeysFromArg(argNode, mod, env, seen) {
    if (!argNode) return [];
    const arg = resolveNode(evalExpression(mod, argNode, env, seen), seen);
    if (arg.kind !== "object") return [];
    return arg.fields.map((field) => field.name);
  }

  function regexPatternFromNode(rawNode, mod) {
    if (!rawNode) return null;
    let raw = unwrapExpression(rawNode);
    if (raw && ts.isIdentifier(raw)) {
      const binding = resolveBinding(mod, raw.text);
      if (binding) {
        const decl = getDeclaration(binding.mod, binding.name);
        if (decl?.kind === "const") {
          raw = unwrapExpression(decl.init);
        } else if (decl?.kind === "function") {
          return null;
        }
      }
    }
    if (!raw || raw.kind !== ts.SyntaxKind.RegularExpressionLiteral) return null;
    const text = raw.text;
    const end = text.lastIndexOf("/");
    if (end <= 0) return null;
    return { pattern: text.slice(1, end), flags: text.slice(end + 1) };
  }

  function applyMethod(rawReceiver, method, rawArgs, mod, env, seen) {
    const resolveForShape = [
      "extend",
      "merge",
      "and",
      "omit",
      "pick",
      "partial",
      "min",
      "max",
      "length",
      "regex",
      "int",
      "positive",
      "nonnegative",
      "negative",
      "strict",
      "passthrough",
      "catchall",
    ];
    const resolved = resolveForShape.includes(method)
      ? resolveNode(rawReceiver, seen)
      : rawReceiver;
    const argNode = rawArgs[0];
    const markUnsupported = () =>
      cloneNode(resolved, {
        unsupported: [...(resolved.unsupported ?? []), method],
      });
    if (method === "extend") {
      if (resolved.kind === "object" && argNode) {
        const extra = resolveNode(evalExpression(mod, argNode, env, seen), seen);
        if (extra.kind === "object") {
          return cloneNode(resolved, { fields: mergeFields(resolved.fields, extra.fields) });
        }
      }
      return resolved;
    }
    if (method === "merge" || method === "and") {
      const other = argNode ? resolveNode(evalExpression(mod, argNode, env, seen), seen) : null;
      if (resolved.kind === "object" && other?.kind === "object") {
        return cloneNode(resolved, { fields: mergeFields(resolved.fields, other.fields) });
      }
      if (resolved.kind === "union" && other?.kind === "object") {
        return cloneNode(resolved, {
          extraFields: mergeFields(resolved.extraFields ?? [], other.fields),
        });
      }
      if (resolved.kind === "object" && other?.kind === "union") {
        return cloneNode(other, { extraFields: resolved.fields });
      }
      return resolved;
    }
    if (method === "or") {
      const other = argNode ? evalExpression(mod, argNode, env, seen) : { kind: "unknown" };
      return { kind: "union", variants: [rawReceiver, other] };
    }
    if (method === "catchall") {
      if (resolved.kind !== "object" || !argNode) return resolved;
      const catchall = resolveNode(evalExpression(mod, argNode, env, seen), seen);
      return cloneNode(resolved, { unknownKeys: "catchall", catchall });
    }
    if (method === "omit" || method === "pick") {
      if (resolved.kind !== "object") return resolved;
      const keys = new Set(objectKeysFromArg(argNode, mod, env, seen));
      const fields =
        method === "omit"
          ? resolved.fields.filter((field) => !keys.has(field.name))
          : resolved.fields.filter((field) => keys.has(field.name));
      return cloneNode(resolved, { fields });
    }
    if (method === "partial") {
      let keys = null;
      if (argNode) {
        const arg = resolveNode(evalExpression(mod, argNode, env, seen), seen);
        if (arg.kind === "object") keys = new Set(arg.fields.map((field) => field.name));
      }
      if (resolved.kind !== "object") return cloneNode(resolved, { optional: true });
      return cloneNode(resolved, {
        fields: resolved.fields.map((field) =>
          !keys || keys.has(field.name)
            ? { ...field, schema: cloneNode(field.schema, { optional: true }) }
            : field,
        ),
      });
    }
    if (method === "optional") return cloneNode(resolved, { optional: true });
    if (method === "nullable") return cloneNode(resolved, { nullable: true });
    if (method === "nullish") return cloneNode(resolved, { optional: true, nullable: true });
    if (method === "default" || method === "prefault") {
      const defaultValue = argNode
        ? literalValue(evalExpression(mod, argNode, env, seen), mod, env, seen)
        : undefined;
      return cloneNode(resolved, { hasDefault: true, defaultValue });
    }
    if (method === "passthrough" || method === "strict" || method === "strip") {
      if (resolved.kind !== "object") return resolved;
      if (method === "passthrough") return cloneNode(resolved, { unknownKeys: "passthrough" });
      if (method === "strict") return cloneNode(resolved, { unknownKeys: "strict" });
      return cloneNode(resolved, { unknownKeys: "strip" });
    }
    if (method === "int") return cloneNode(resolved, { integer: true });
    if (method === "positive" || method === "nonnegative" || method === "negative") {
      if (resolved.kind !== "number") return resolved;
      if (method === "positive") {
        if (resolved.integer) return cloneNode(resolved, { minimum: 1 });
        return cloneNode(resolved, { exclusiveMinimum: 0 });
      }
      if (method === "nonnegative") return cloneNode(resolved, { minimum: 0 });
      if (resolved.integer) return cloneNode(resolved, { maximum: -1 });
      return cloneNode(resolved, { exclusiveMaximum: 0 });
    }
    if (method === "min" || method === "max") {
      const bound = argNode
        ? literalValue(evalExpression(mod, argNode, env, seen), mod, env, seen)
        : undefined;
      if (typeof bound !== "number") return resolved;
      if (resolved.kind === "number") {
        return cloneNode(resolved, method === "min" ? { minimum: bound } : { maximum: bound });
      }
      if (resolved.kind === "string") {
        return cloneNode(resolved, method === "min" ? { minLength: bound } : { maxLength: bound });
      }
      if (resolved.kind === "array") {
        return cloneNode(resolved, method === "min" ? { minItems: bound } : { maxItems: bound });
      }
      return resolved;
    }
    if (method === "length") {
      const bound = argNode
        ? literalValue(evalExpression(mod, argNode, env, seen), mod, env, seen)
        : undefined;
      if (typeof bound !== "number") return markUnsupported();
      if (resolved.kind === "array") {
        return cloneNode(resolved, { minItems: bound, maxItems: bound });
      }
      if (resolved.kind === "string") {
        return cloneNode(resolved, { minLength: bound, maxLength: bound });
      }
      return resolved;
    }
    if (method === "regex") {
      const parsed = regexPatternFromNode(argNode, mod);
      if (!parsed) return markUnsupported();
      return cloneNode(resolved, {
        pattern: parsed.pattern,
        ...(parsed.flags ? { patternFlags: parsed.flags } : {}),
      });
    }
    if (method === "trim") return cloneNode(resolved, { trimmed: true });
    if (method === "transform" || method === "catch" || method === "pipe") {
      return markUnsupported();
    }
    if (["refine", "superRefine", "check"].includes(method)) {
      return markUnsupported();
    }
    if (
      [
        "readonly",
        "describe",
        "meta",
        "brand",
        "datetime",
        "nonempty",
        "email",
        "url",
        "uuid",
        "finite",
        "safe",
        "multipleOf",
      ].includes(method)
    ) {
      return resolved;
    }
    return resolved;
  }

  function evalCall(mod, node, env, seen) {
    const callee = unwrapExpression(node.expression);
    if (ts.isPropertyAccessExpression(callee)) {
      if (ts.isIdentifier(callee.expression) && callee.expression.text === "z") {
        return evalZodCall(callee.name.text, node.arguments, mod, env, seen);
      }
      const receiver = evalExpression(mod, callee.expression, env, seen);
      return applyMethod(receiver, callee.name.text, node.arguments, mod, env, seen);
    }
    if (!ts.isIdentifier(callee)) return { kind: "unknown" };
    if (env.has(callee.text)) {
      const value = env.get(callee.text);
      if (value.kind === "functionRef") {
        return callFunction(value, node.arguments, mod, env, seen);
      }
      return resolveNode(value, seen);
    }
    const binding = resolveBinding(mod, callee.text);
    if (!binding) return { kind: "unknown" };
    const decl = getDeclaration(binding.mod, binding.name);
    if (decl?.kind === "function") {
      return callFunction({ decl, mod: binding.mod }, node.arguments, mod, env, seen);
    }
    const value = resolveNode({ kind: "ref", mod: binding.mod, name: binding.name }, seen);
    if (value.kind === "functionRef") {
      return callFunction(value, node.arguments, mod, env, seen);
    }
    return value;
  }

  function evalPropertyAccess(mod, node, env, seen) {
    if (ts.isIdentifier(node.expression)) {
      const namespaceTarget = mod.namespaceImportTargets?.get(node.expression.text);
      if (namespaceTarget) {
        const binding = lookupExport(modules.get(namespaceTarget), node.name.text);
        if (!binding) return { kind: "unknown" };
        return evalBindingReference(binding);
      }
    }
    if (node.name.text === "shape") {
      const receiver = resolveNode(evalExpression(mod, node.expression, env, seen), seen);
      if (receiver.kind === "object") return { kind: "object", fields: receiver.fields };
      return { kind: "unknown" };
    }
    if (node.name.text === "options") {
      const receiver = resolveNode(evalExpression(mod, node.expression, env, seen), seen);
      if (receiver.kind === "union") return { kind: "array", items: receiver.variants };
      if (receiver.kind === "enum") {
        return {
          kind: "array",
          items: receiver.values.map((value) => ({ kind: "literal", value })),
        };
      }
      return { kind: "unknown" };
    }
    const receiver = resolveNode(evalExpression(mod, node.expression, env, seen), seen);
    if (receiver.kind === "object") {
      const field = receiver.fields.find((entry) => entry.name === node.name.text);
      if (field) return field.schema;
    }
    return { kind: "unknown" };
  }

  function evalBindingReference(binding) {
    if (!binding || binding.namespaceTarget) return { kind: "unknown" };
    const decl = getDeclaration(binding.mod, binding.name);
    if (!decl) return { kind: "external", name: binding.name };
    if (decl.kind === "function") return { kind: "functionRef", decl, mod: binding.mod };
    return { kind: "ref", mod: binding.mod, name: binding.name };
  }

  function evalElementAccess(mod, node, env, seen) {
    const base = resolveNode(evalExpression(mod, node.expression, env, seen), seen);
    const argument = node.argumentExpression
      ? literalValue(evalExpression(mod, node.argumentExpression, env, seen), mod, env, seen)
      : undefined;
    if (base.kind === "array" && typeof argument === "number") {
      return base.items[argument] ?? { kind: "unknown" };
    }
    if (base.kind === "object" && argument !== undefined) {
      const field = base.fields.find((entry) => entry.name === String(argument));
      if (field) return field.schema;
    }
    return { kind: "unknown" };
  }

  function evalExpression(mod, rawNode, env = new Map(), seen = new Set()) {
    const node = unwrapExpression(rawNode);
    if (!node) return { kind: "unknown" };
    if (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node)) {
      return { kind: "literal", value: node.text };
    }
    if (ts.isNumericLiteral(node)) {
      return { kind: "literal", value: Number(node.text.replaceAll("_", "")) };
    }
    if (ts.isPrefixUnaryExpression(node)) {
      const value = literalValue(evalExpression(mod, node.operand, env, seen), mod, env, seen);
      if (typeof value !== "number") return { kind: "unknown" };
      const operator = node.operator;
      if (operator === ts.SyntaxKind.MinusToken) return { kind: "literal", value: -value };
      if (operator === ts.SyntaxKind.PlusToken) return { kind: "literal", value: value };
      return { kind: "unknown" };
    }
    if (node.kind === ts.SyntaxKind.TrueKeyword) return { kind: "literal", value: true };
    if (node.kind === ts.SyntaxKind.FalseKeyword) return { kind: "literal", value: false };
    if (node.kind === ts.SyntaxKind.NullKeyword) return { kind: "literal", value: null };
    if (ts.isIdentifier(node)) return evalIdentifier(mod, node, env);
    if (ts.isArrayLiteralExpression(node)) return evalArrayLiteral(mod, node, env, seen);
    if (ts.isObjectLiteralExpression(node)) return evalObjectLiteral(mod, node, env, seen);
    if (ts.isCallExpression(node)) return evalCall(mod, node, env, seen);
    if (ts.isPropertyAccessExpression(node)) return evalPropertyAccess(mod, node, env, seen);
    if (ts.isElementAccessExpression(node)) return evalElementAccess(mod, node, env, seen);
    if (ts.isArrowFunction(node) || ts.isFunctionExpression(node)) {
      return { kind: "arrow", node, mod };
    }
    return { kind: "unknown" };
  }

  function referenceTarget(module, name, seen = new Set()) {
    const binding = resolveBinding(module, name, seen);
    if (!binding) return null;
    return { file: binding.mod.file, name: binding.name };
  }

  function fieldInfo(field, module, seen = new Set()) {
    const raw = field.schema;
    let refName = null;
    let refTarget = null;
    let refSource = null;
    if (raw.kind === "ref") refSource = raw;
    else if (raw.kind === "array" && raw.item?.kind === "ref") refSource = raw.item;
    if (refSource) {
      const target = referenceTarget(refSource.mod ?? module, refSource.name);
      if (target) {
        refName = target.name;
        refTarget = target;
      }
    }
    const resolved = resolveNode(raw, seen);
    const optional = Boolean(raw.optional || resolved.optional);
    const nullable = Boolean(raw.nullable || resolved.nullable);
    const isArray = raw.kind === "array" || resolved.kind === "array";
    let enumValues = null;
    if (resolved.kind === "enum") enumValues = resolved.values;
    return { refName, refTarget, optional, nullable, resolved, enumValues, isArray };
  }

  function collectObjectSchema(node, module, seen = new Set()) {
    const fields = [];
    const refs = new Map();
    const children = new Map();
    const refTargets = new Map();
    const refArrays = new Set();
    const optional = new Set();
    const nullable = new Set();
    const variantOnly = new Set();
    const enumFields = [];
    const seenField = new Set();
    // Carry the actual declaring module's schema, not just a bare type name.
    // Delay descent until an emit site has a value (schemas may be recursive).
    const rememberChild = (name, infos) => {
      const array = infos.every((info) => info.isArray);
      if (array) refArrays.add(name);
      else if (infos.some((info) => info.isArray)) return;
      const nodes = infos.map((info) => (array ? resolveNode(info.resolved.item) : info.resolved));
      if (!nodes.every((child) => ["object", "union", "intersection"].includes(child.kind))) return;
      const shape = nodes.length === 1 ? nodes[0] : { kind: "union", variants: nodes };
      children.set(name, () => collectObjectSchema(shape, module));
    };
    const pushField = (field) => {
      if (seenField.has(field.name)) return;
      seenField.add(field.name);
      fields.push(field.name);
      const info = fieldInfo(field, module, seen);
      if (info.refName) {
        refs.set(field.name, info.refName);
        if (info.refTarget) refTargets.set(field.name, info.refTarget);
      }
      rememberChild(field.name, [info]);
      if (info.optional) optional.add(field.name);
      if (info.nullable) nullable.add(field.name);
      if (info.enumValues) enumFields.push({ field: field.name, values: info.enumValues });
    };
    for (const field of node.kind === "object" ? node.fields : []) pushField(field);
    if (node.kind === "union") {
      const variants = (node.variants ?? [])
        .map((variant) => resolveNode(variant, seen))
        .filter((variant) => variant.kind === "object");
      if (node.extraFields) {
        for (const field of node.extraFields) pushField(field);
      }
      if (variants.length) {
        const allNames = [];
        const perVariant = variants.map((variant) => {
          const names = new Set(variant.fields.map((field) => field.name));
          for (const name of names) if (!allNames.includes(name)) allNames.push(name);
          return { variant, names };
        });
        for (const name of allNames) {
          let presentInAll = true;
          let anyOptional = false;
          let allNullable = true;
          const infos = [];
          for (const { variant, names } of perVariant) {
            if (!names.has(name)) {
              presentInAll = false;
              continue;
            }
            const field = variant.fields.find((entry) => entry.name === name);
            const info = fieldInfo(field, module, seen);
            if (info.optional) anyOptional = true;
            if (!info.nullable) allNullable = false;
            infos.push(info);
            if (info.refName && !refs.has(name)) {
              refs.set(name, info.refName);
              if (info.refTarget) refTargets.set(name, info.refTarget);
            }
          }
          if (!fields.includes(name) && infos.length) {
            rememberChild(name, infos);
            fields.push(name);
            if (!presentInAll || anyOptional) optional.add(name);
            if (allNullable) nullable.add(name);
            if (!presentInAll) {
              optional.add(name);
              variantOnly.add(name);
            }
          }
        }
      }
    } else if (node.kind === "intersection") {
      const left = resolveNode(node.left, seen);
      const right = resolveNode(node.right, seen);
      for (const part of [left, right]) {
        if (part.kind === "object") {
          for (const field of part.fields) pushField(field);
        }
      }
    }
    return {
      kind: node.kind,
      fields,
      refs,
      children,
      refTargets,
      refArrays,
      optional,
      nullable,
      variantOnly,
      enumFields,
      opaque: false,
    };
  }

  function payloadNodeFor(node, module, seen = new Set()) {
    if (node.kind !== "object") return null;
    const payloadField = node.fields.find((field) => field.name === "payload");
    if (!payloadField) return null;
    return resolveNode(payloadField.schema, seen);
  }

  function opaqueFieldsView(base) {
    return {
      ...base,
      fields: [],
      children: new Map(),
      refs: new Map(),
      refTargets: new Map(),
      refArrays: new Set(),
      optional: new Set(),
      nullable: new Set(),
      variantOnly: new Set(),
      enumFields: [],
      opaque: true,
    };
  }

  function messageFieldsView(node, module, seen = new Set()) {
    const base = collectObjectSchema(node, module, seen);
    if (node.kind !== "object" || !node.fields.some((field) => field.name === "payload")) {
      return {
        ...base,
        fields: base.fields.filter((field) => field !== "type" && field !== "payload"),
      };
    }
    const payload = payloadNodeFor(node, module, seen);
    if (!payload) return opaqueFieldsView(base);
    const payloadResolved = payload.kind === "ref" ? resolveNode(payload, seen) : payload;
    if (
      payloadResolved.kind === "object" ||
      payloadResolved.kind === "union" ||
      payloadResolved.kind === "intersection"
    ) {
      const info = collectObjectSchema(payloadResolved, module, seen);
      return {
        ...info,
        fields: info.fields.filter((field) => field !== "type" && field !== "payload"),
        opaque: false,
      };
    }
    return opaqueFieldsView(base);
  }

  function keyOf(node, module, seen = new Set()) {
    const typeField = node.kind === "object" ? node.fields.find((f) => f.name === "type") : null;
    if (typeField) {
      const resolved = resolveNode(typeField.schema, seen);
      if (resolved.kind === "literal" && typeof resolved.value === "string") {
        return { key: resolved.value, kind: "type" };
      }
    }
    const statusField =
      node.kind === "object" ? node.fields.find((f) => f.name === "status") : null;
    if (statusField) {
      const resolved = resolveNode(statusField.schema, seen);
      if (resolved.kind === "literal" && typeof resolved.value === "string") {
        return { key: resolved.value, kind: "status" };
      }
    }
    return { key: null, kind: null };
  }

  function declarationNodes() {
    const out = [];
    for (const mod of modules.values()) {
      for (const [name, decl] of mod.declarations) {
        if (decl.kind !== "const") continue;
        if (!name.endsWith("Schema") && !name.startsWith("Session") && !name.startsWith("WS")) {
          continue;
        }
        out.push({ mod, name, decl });
      }
    }
    return out;
  }

  function schemaMap() {
    const map = new Map();
    for (const { mod, name } of declarationNodes()) {
      const node = evalDeclaration(mod, name);
      if (!node || ["literal", "array", "external", "unknown", "functionRef"].includes(node.kind)) {
        continue;
      }
      const resolved = resolveNode(node);
      if (!["object", "union", "intersection"].includes(resolved.kind)) continue;
      const view = messageFieldsView(resolved, mod);
      const { key, kind } = keyOf(resolved, mod);
      map.set(name, {
        schemaName: name,
        file: mod.file,
        key,
        kind,
        fields: view.fields,
        refs: view.refs,
        children: view.children,
        refTargets: view.refTargets,
        refArrays: view.refArrays,
        optional: view.optional,
        nullable: view.nullable,
        variantOnly: view.variantOnly,
        enumFields: view.enumFields,
        opaque: view.opaque,
      });
    }
    return map;
  }

  function arrayElementsOf(mod, expressionNode, visited = new Set()) {
    const node = unwrapExpression(expressionNode);
    if (!node) return null;
    if (ts.isArrayLiteralExpression(node)) return { mod, elements: node.elements };
    if (!ts.isIdentifier(node)) return null;
    const binding = resolveBinding(mod, node.text);
    if (!binding) return null;
    const key = `${binding.mod.file}#${binding.name}`;
    if (visited.has(key)) return null;
    const decl = getDeclaration(binding.mod, binding.name);
    if (!decl || decl.kind !== "const") return null;
    const nextVisited = new Set(visited);
    nextVisited.add(key);
    return arrayElementsOf(binding.mod, decl.init, nextVisited);
  }

  function unionArrayOf(mod, initNode) {
    const node = unwrapExpression(initNode);
    if (!node) return null;
    if (ts.isIdentifier(node)) {
      const binding = resolveBinding(mod, node.text);
      if (!binding) return null;
      const decl = getDeclaration(binding.mod, binding.name);
      if (!decl || decl.kind !== "const") return null;
      return unionArrayOf(binding.mod, decl.init);
    }
    if (!ts.isCallExpression(node)) return null;
    const callee = unwrapExpression(node.expression);
    if (!ts.isPropertyAccessExpression(callee)) return null;
    const method = callee.name.text;
    if (method === "discriminatedUnion") return node.arguments[1] ?? null;
    if (method === "union") return node.arguments[0] ?? null;
    return null;
  }

  function collectUnionMembers(unionMod, arrayNode, members, visited = new Set()) {
    const resolvedArray = arrayElementsOf(unionMod, arrayNode, visited);
    if (!resolvedArray) return;
    for (const element of resolvedArray.elements) {
      if (ts.isSpreadElement(element)) {
        collectUnionMembers(resolvedArray.mod, element.expression, members, visited);
        continue;
      }
      if (!ts.isIdentifier(element)) continue;
      const binding = resolveBinding(resolvedArray.mod, element.text);
      members.push({
        schemaName: element.text,
        target: binding ? { mod: binding.mod, name: binding.name } : null,
      });
    }
  }

  function unionMemberEntries(unionName = "SessionInboundMessageSchema") {
    let unionDecl = null;
    for (const mod of modules.values()) {
      if (!mod.declarations.has(unionName)) continue;
      unionDecl = { mod, name: unionName };
      break;
    }
    if (!unionDecl) return [];
    const node = evalDeclaration(unionDecl.mod, unionDecl.name);
    const resolved = resolveNode(node);
    if (resolved.kind !== "union") return [];
    const decl = unionDecl.mod.declarations.get(unionDecl.name);
    const rawArray = decl ? unionArrayOf(unionDecl.mod, decl.init) : null;
    const members = [];
    if (rawArray) {
      collectUnionMembers(unionDecl.mod, rawArray, members);
      return members;
    }
    for (const variant of resolved.variants ?? []) {
      if (variant.kind !== "ref") continue;
      members.push({
        schemaName: variant.name,
        target: { mod: variant.mod, name: variant.name },
      });
    }
    return members;
  }

  function schemaInfoForTarget(target, schemaName, viewBuilder) {
    const node = evalDeclaration(target.mod, target.name);
    const resolved = resolveNode(node);
    const view = viewBuilder(resolved, target.mod);
    const { key, kind } = keyOf(resolved, target.mod);
    return {
      schemaName,
      declarationName: target.name,
      file: target.mod.file,
      key,
      kind,
      fields: view.fields,
      refs: view.refs,
      children: view.children,
      refTargets: view.refTargets,
      refArrays: view.refArrays,
      optional: view.optional,
      nullable: view.nullable,
      variantOnly: view.variantOnly,
      enumFields: view.enumFields,
      opaque: view.opaque,
    };
  }

  function unionSchemaMap(unionName) {
    const map = new Map();
    for (const member of unionMemberEntries(unionName)) {
      if (!member.target) {
        map.set(member.schemaName, null);
        continue;
      }
      map.set(
        member.schemaName,
        schemaInfoForTarget(member.target, member.schemaName, (resolved, mod) =>
          messageFieldsView(resolved, mod),
        ),
      );
    }
    return map;
  }

  function memberSchemaMap(unionName) {
    const map = new Map();
    for (const member of unionMemberEntries(unionName)) {
      if (!member.target) {
        map.set(member.schemaName, null);
        continue;
      }
      map.set(
        member.schemaName,
        schemaInfoForTarget(member.target, member.schemaName, (resolved, mod) =>
          collectObjectSchema(resolved, mod),
        ),
      );
    }
    return map;
  }

  function schemaListRaw() {
    const out = [];
    for (const { mod, name } of declarationNodes()) {
      const node = evalDeclaration(mod, name);
      if (!node || ["literal", "array", "external", "unknown", "functionRef"].includes(node.kind)) {
        continue;
      }
      const resolved = resolveNode(node);
      if (!["object", "union", "intersection"].includes(resolved.kind)) continue;
      const { key, kind } = keyOf(resolved, mod);
      if (!key) continue;
      const rawInfo = collectObjectSchema(resolved, mod);
      out.push({
        schemaName: name,
        key,
        kind,
        fields: rawInfo.fields,
        enumFields: rawInfo.enumFields,
      });
    }
    return out;
  }

  return {
    files,
    modules,
    schemaMap,
    schemaListRaw,
    unionMemberEntries,
    unionSchemaMap,
    memberSchemaMap,
    resolveSpecifier: (fromFile, specifier) => resolveSpecifier(fromFile, specifier, fileSet),
    resolveNode,
    evalDeclaration,
  };
}

export function analyzeProtocolSource(source, file = "web/src/protocol/messages.ts") {
  return createProtocolProgram([[file, source]]);
}

export function analyzeProtocol(root) {
  const files = listProtocolFiles(root);
  const entries = files.map((file) => [file, fs.readFileSync(path.join(root, file), "utf8")]);
  return createProtocolProgram(entries);
}

/** Parse schemas from a single source string (kept for the parity unit tests). */
export function parseSchemaMapFromSource(source) {
  const program = analyzeProtocolSource(source);
  return program.schemaMap();
}

export function parseProtocolSchemaListFromSource(source) {
  return analyzeProtocolSource(source).schemaListRaw();
}

export function unionMemberNamesFromSource(source, unionName) {
  const program = analyzeProtocolSource(source);
  const entries = program.unionMemberEntries(unionName);
  return new Set(entries.map((entry) => entry.schemaName));
}
