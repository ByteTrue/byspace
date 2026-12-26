import path from "node:path";
import ts from "typescript";

export const SOURCE_EXTENSIONS = [".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"];

export const WIRE_SCHEMA_ROOT = "web/src/protocol/";

export const CLIENT_PERSISTENCE_SCHEMA_HOMES = [
  "web/src/stores/",
  "web/src/panels/",
  "web/src/runtime/replica-cache/",
  "web/src/types/host-connection.ts",
];

const TEST_FILE_PATTERN = /\.(?:test|spec)\.[cm]?[jt]sx?$/;

// NodeNext-style imports name the emitted .js file while the source beside it is .ts/.tsx.
const EMITTED_TO_SOURCE_EXTENSIONS = {
  ".js": [".ts", ".tsx", ".js", ".jsx"],
  ".jsx": [".tsx", ".jsx"],
  ".mjs": [".mts", ".mjs"],
  ".cjs": [".cts", ".cjs"],
};

export function isTestFile(file) {
  return TEST_FILE_PATTERN.test(file);
}

function normalizeFile(file) {
  return file.replaceAll("\\", "/");
}

function scriptKindFor(file) {
  if (file.endsWith(".tsx") || file.endsWith(".jsx")) return ts.ScriptKind.TSX;
  if (file.endsWith(".js") || file.endsWith(".mjs") || file.endsWith(".cjs")) {
    return ts.ScriptKind.JSX;
  }
  return ts.ScriptKind.TS;
}

function resolveSpecifier(importer, specifier, fileSet) {
  let candidate = null;
  if (specifier.startsWith("@/")) {
    candidate = path.posix.normalize(`web/src/${specifier.slice(2)}`);
  } else if (specifier.startsWith("./") || specifier.startsWith("../")) {
    candidate = path.posix.normalize(path.posix.join(path.posix.dirname(importer), specifier));
  }
  if (candidate === null) return { internal: false, candidate: null, resolved: null };

  const attempts = [];
  const attempt = (file) => {
    if (!attempts.includes(file)) attempts.push(file);
  };
  attempt(candidate);
  const extension = path.posix.extname(candidate).toLowerCase();
  const replacements = EMITTED_TO_SOURCE_EXTENSIONS[extension];
  if (replacements) {
    const stem = candidate.slice(0, -extension.length);
    for (const replacement of replacements) attempt(stem + replacement);
  }
  // A dotted name such as `foo.types` is still an extensionless module whose file is `foo.types.ts`.
  for (const sourceExtension of SOURCE_EXTENSIONS) attempt(candidate + sourceExtension);
  for (const sourceExtension of SOURCE_EXTENSIONS) {
    attempt(`${candidate}/index${sourceExtension}`);
  }
  const resolved = attempts.find((file) => fileSet.has(file)) ?? null;
  return { internal: true, candidate, resolved };
}

function moduleSpecifiers(sf) {
  const specifiers = [];
  const add = (specifier) => {
    if (!specifiers.includes(specifier)) specifiers.push(specifier);
  };
  const visit = (node) => {
    if (ts.isImportDeclaration(node) && ts.isStringLiteral(node.moduleSpecifier)) {
      add(node.moduleSpecifier.text);
    } else if (
      ts.isExportDeclaration(node) &&
      node.moduleSpecifier &&
      ts.isStringLiteral(node.moduleSpecifier)
    ) {
      add(node.moduleSpecifier.text);
    } else if (
      ts.isImportEqualsDeclaration(node) &&
      ts.isExternalModuleReference(node.moduleReference) &&
      ts.isStringLiteral(node.moduleReference.expression)
    ) {
      add(node.moduleReference.expression.text);
    } else if (ts.isCallExpression(node)) {
      const callee = node.expression;
      const isDynamicImport = callee.kind === ts.SyntaxKind.ImportKeyword;
      const isRequire = ts.isIdentifier(callee) && callee.text === "require";
      const isViMock =
        ts.isPropertyAccessExpression(callee) &&
        (callee.name.text === "mock" || callee.name.text === "doMock") &&
        ts.isIdentifier(callee.expression) &&
        callee.expression.text === "vi";
      const first = node.arguments[0];
      if ((isDynamicImport || isRequire || isViMock) && first && ts.isStringLiteral(first)) {
        add(first.text);
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(sf);
  return specifiers;
}

function hasModifier(node, kind) {
  return node.modifiers?.some((modifier) => modifier.kind === kind) ?? false;
}

function isAmbientStatement(statement) {
  return hasModifier(statement, ts.SyntaxKind.DeclareKeyword);
}

function isSchemaName(name) {
  return name.length > "Schema".length && name.endsWith("Schema");
}

function addBindingNames(name, target) {
  if (ts.isIdentifier(name)) {
    target.add(name.text);
  } else if (ts.isObjectBindingPattern(name) || ts.isArrayBindingPattern(name)) {
    for (const element of name.elements) {
      if (ts.isBindingElement(element)) addBindingNames(element.name, target);
    }
  }
}

function recordDeclarationBindings(statement, values, types) {
  if (ts.isVariableStatement(statement)) {
    const target = isAmbientStatement(statement) ? types : values;
    for (const declaration of statement.declarationList.declarations) {
      addBindingNames(declaration.name, target);
    }
    return true;
  }
  if (ts.isTypeAliasDeclaration(statement) || ts.isInterfaceDeclaration(statement)) {
    types.add(statement.name.text);
    return true;
  }
  if (
    (ts.isFunctionDeclaration(statement) ||
      ts.isClassDeclaration(statement) ||
      ts.isEnumDeclaration(statement)) &&
    statement.name
  ) {
    const target = isAmbientStatement(statement) ? types : values;
    target.add(statement.name.text);
    return true;
  }
  return false;
}

function recordImportBindings(statement, types, imports) {
  if (ts.isImportEqualsDeclaration(statement)) {
    (statement.isTypeOnly ? types : imports).add(statement.name.text);
    return;
  }
  if (!ts.isImportDeclaration(statement) || !statement.importClause) return;
  const clause = statement.importClause;
  const addImport = (name, typeOnly) => {
    (typeOnly ? types : imports).add(name);
  };
  if (clause.name) addImport(clause.name.text, clause.isTypeOnly);
  const namedBindings = clause.namedBindings;
  if (namedBindings && ts.isNamedImports(namedBindings)) {
    for (const element of namedBindings.elements) {
      addImport(element.name.text, clause.isTypeOnly || element.isTypeOnly);
    }
  } else if (namedBindings && ts.isNamespaceImport(namedBindings)) {
    addImport(namedBindings.name.text, clause.isTypeOnly);
  }
}

function topLevelBindings(sf) {
  const values = new Set();
  const types = new Set();
  const imports = new Set();
  for (const statement of sf.statements) {
    if (recordDeclarationBindings(statement, values, types)) continue;
    recordImportBindings(statement, types, imports);
  }
  return { values, types, imports };
}

function addAliasedSchemaName(names, localName, exportedName) {
  if (isSchemaName(exportedName)) names.add(exportedName);
  else if (isSchemaName(localName)) names.add(localName);
}

function unwrapExpression(expression) {
  let current = expression;
  while (
    ts.isParenthesizedExpression(current) ||
    ts.isAsExpression(current) ||
    ts.isSatisfiesExpression(current) ||
    ts.isNonNullExpression(current) ||
    ts.isTypeAssertionExpression(current)
  ) {
    current = current.expression;
  }
  return current;
}

function isZodSchemaExpression(expression) {
  let current = unwrapExpression(expression);
  while (true) {
    if (ts.isCallExpression(current)) {
      current = unwrapExpression(current.expression);
      continue;
    }
    if (ts.isPropertyAccessExpression(current)) {
      if (ts.isIdentifier(current.expression) && current.expression.text === "z") return true;
      current = unwrapExpression(current.expression);
      continue;
    }
    return ts.isIdentifier(current) && current.text === "z";
  }
}

function defaultSchemaName(expression, bindings) {
  const current = unwrapExpression(expression);
  if (ts.isIdentifier(current)) {
    const name = current.text;
    if (bindings.imports.has(name)) return null;
    if (bindings.types.has(name) && !bindings.values.has(name)) return null;
    return isSchemaName(name) ? name : null;
  }
  if ((ts.isFunctionExpression(current) || ts.isClassExpression(current)) && current.name) {
    return isSchemaName(current.name.text) ? current.name.text : null;
  }
  return isZodSchemaExpression(current) ? "default" : null;
}

function exportedDeclarationSchemaNames(statement) {
  if (isAmbientStatement(statement) || !hasModifier(statement, ts.SyntaxKind.ExportKeyword)) {
    return [];
  }
  if (ts.isVariableStatement(statement)) {
    const names = new Set();
    for (const declaration of statement.declarationList.declarations) {
      addBindingNames(declaration.name, names);
    }
    return [...names];
  }
  if (ts.isFunctionDeclaration(statement) || ts.isClassDeclaration(statement)) {
    return statement.name ? [statement.name.text] : [];
  }
  if (ts.isEnumDeclaration(statement)) return [statement.name.text];
  return [];
}

function exportedClauseSchemaNames(statement, bindings) {
  if (statement.isTypeOnly || !statement.exportClause) return [];
  if (ts.isNamespaceExport(statement.exportClause)) {
    const name = statement.exportClause.name.text;
    return isSchemaName(name) ? [name] : [];
  }
  if (!ts.isNamedExports(statement.exportClause)) return [];
  const fromModule = statement.moduleSpecifier !== undefined;
  const isForwardedImport = (name) =>
    !fromModule &&
    (bindings.imports.has(name) || (bindings.types.has(name) && !bindings.values.has(name)));
  const names = new Set();
  for (const element of statement.exportClause.elements) {
    if (element.isTypeOnly) continue;
    const exportedName = element.name.text;
    const localName = element.propertyName?.text ?? exportedName;
    if (isForwardedImport(localName)) continue;
    addAliasedSchemaName(names, localName, exportedName);
  }
  return [...names];
}

function exportedSchemaNames(sf) {
  const bindings = topLevelBindings(sf);
  const names = new Set();
  for (const statement of sf.statements) {
    if (ts.isExportDeclaration(statement)) {
      for (const name of exportedClauseSchemaNames(statement, bindings)) names.add(name);
    } else if (ts.isExportAssignment(statement)) {
      if (statement.isExportEquals) continue;
      const name = defaultSchemaName(statement.expression, bindings);
      if (name) names.add(name);
    } else {
      for (const name of exportedDeclarationSchemaNames(statement)) {
        if (isSchemaName(name)) names.add(name);
      }
    }
  }
  return [...names].sort();
}

function isPureReExport(sf) {
  if (sf.statements.length === 0) return false;
  for (const statement of sf.statements) {
    if (ts.isExportDeclaration(statement) && statement.moduleSpecifier) continue;
    return false;
  }
  return true;
}

function directoryOf(file) {
  if (!file.startsWith("web/src/")) return null;
  return file.slice("web/src/".length).split("/")[0] || null;
}

function cyclicDirectoryComponentsFor(files, importsByFile) {
  const directories = new Set();
  for (const file of files) {
    if (isTestFile(file)) continue;
    const directory = directoryOf(file);
    if (directory) directories.add(directory);
  }

  const edges = new Map();
  for (const directory of directories) edges.set(directory, new Set());
  for (const [importer, imports] of importsByFile) {
    if (isTestFile(importer)) continue;
    const from = directoryOf(importer);
    if (!from) continue;
    for (const edge of imports) {
      if (!edge.resolved || isTestFile(edge.resolved)) continue;
      const to = directoryOf(edge.resolved);
      if (!to || to === from || !directories.has(to)) continue;
      edges.get(from).add(to);
    }
  }

  let nextIndex = 0;
  const cyclicComponents = [];
  const stack = [];
  const onStack = new Set();
  const indices = new Map();
  const lowLinks = new Map();

  const connect = (directory) => {
    indices.set(directory, nextIndex);
    lowLinks.set(directory, nextIndex);
    nextIndex += 1;
    stack.push(directory);
    onStack.add(directory);

    const targets = [...edges.get(directory)].sort();
    for (const target of targets) {
      if (!indices.has(target)) {
        connect(target);
        lowLinks.set(directory, Math.min(lowLinks.get(directory), lowLinks.get(target)));
      } else if (onStack.has(target)) {
        lowLinks.set(directory, Math.min(lowLinks.get(directory), indices.get(target)));
      }
    }

    if (lowLinks.get(directory) !== indices.get(directory)) return;
    const component = [];
    while (true) {
      const member = stack.pop();
      onStack.delete(member);
      component.push(member);
      if (member === directory) break;
    }
    if (component.length > 1) cyclicComponents.push(component);
  };

  for (const directory of [...directories].sort()) {
    if (!indices.has(directory)) connect(directory);
  }
  return cyclicComponents;
}

function cyclicDirectoryCountFor(files, importsByFile) {
  return cyclicDirectoryComponentsFor(files, importsByFile).reduce(
    (total, component) => total + component.length,
    0,
  );
}

export function analyzeWebSources(entries) {
  const sources = new Map();
  for (const [rawFile, source] of entries) {
    sources.set(normalizeFile(rawFile), source);
  }
  const files = [...sources.keys()].sort();
  const fileSet = new Set(files);

  const importsByFile = new Map();
  const schemaExports = new Map();
  const pureReExports = [];

  for (const file of files) {
    const source = sources.get(file);
    const sf = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true, scriptKindFor(file));
    const edges = moduleSpecifiers(sf).map((specifier) => {
      const resolution = resolveSpecifier(file, specifier, fileSet);
      return {
        specifier,
        internal: resolution.internal,
        candidate: resolution.candidate,
        resolved: resolution.resolved,
      };
    });
    importsByFile.set(file, edges);
    const schemas = exportedSchemaNames(sf);
    if (schemas.length > 0) schemaExports.set(file, schemas);
    if (isPureReExport(sf)) pureReExports.push(file);
  }

  return {
    files,
    sources,
    importsByFile,
    schemaExports,
    pureReExports,
    cyclicDirectoryCount: cyclicDirectoryCountFor(files, importsByFile),
  };
}

const RUNTIME_LAYER_ROOT = "web/src/runtime/";
const RUNTIME_ALLOWED_DIRECTORIES = new Set([
  "runtime",
  "daemon",
  "protocol",
  "timeline",
  "types",
  "utils",
  "platform",
  "storage",
  "hosts",
  "performance",
  "constants",
  "lib",
]);
const RUNTIME_ALLOWED_STORE_FILES = new Set([
  "web/src/stores/session-store.ts",
  "web/src/stores/draft-keys.ts",
]);

export function runtimeLayerViolations(analysis) {
  const violations = new Set();
  for (const [file, imports] of analysis.importsByFile) {
    if (isTestFile(file) || !file.startsWith(RUNTIME_LAYER_ROOT)) continue;
    for (const edge of imports) {
      if (!edge.internal) continue;
      const target = edge.resolved ?? edge.candidate;
      if (!target || !target.startsWith("web/src/")) continue;
      const directory = target.slice("web/src/".length).split("/")[0];
      if (RUNTIME_ALLOWED_DIRECTORIES.has(directory)) continue;
      if (directory === "stores" && RUNTIME_ALLOWED_STORE_FILES.has(target)) continue;
      violations.add(`${file} -> ${edge.specifier}`);
    }
  }
  return [...violations].sort();
}

const NAVIGATION_STORE_ROOT = "web/src/stores/navigation-active-workspace-store/";

export function navigationStoreImportViolations(analysis) {
  const violations = [];
  for (const [file, imports] of analysis.importsByFile) {
    if (isTestFile(file) || !file.startsWith(NAVIGATION_STORE_ROOT)) continue;
    for (const edge of imports) {
      if (!edge.internal) continue;
      const target = edge.resolved ?? edge.candidate;
      if (!target) continue;
      if (target.startsWith("web/src/app/") || target.startsWith("web/src/panels/")) {
        violations.push(`${file} -> ${edge.specifier}`);
      }
    }
  }
  return violations.sort();
}

export function topLevelCallViolations(analysis, file, calleeName) {
  const source = analysis.sources.get(file);
  if (source === undefined) return [];
  const sf = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true);
  const violations = [];
  const visit = (node) => {
    if (
      ts.isFunctionDeclaration(node) ||
      ts.isFunctionExpression(node) ||
      ts.isArrowFunction(node)
    ) {
      return;
    }
    if (
      ts.isCallExpression(node) &&
      ts.isIdentifier(node.expression) &&
      node.expression.text === calleeName
    ) {
      const line = sf.getLineAndCharacterOfPosition(node.getStart(sf)).line + 1;
      violations.push(`${file}:${line}`);
      return;
    }
    ts.forEachChild(node, visit);
  };
  for (const statement of sf.statements) {
    if (ts.isImportDeclaration(statement) || ts.isExportDeclaration(statement)) continue;
    if (
      ts.isInterfaceDeclaration(statement) ||
      ts.isTypeAliasDeclaration(statement) ||
      ts.isFunctionDeclaration(statement)
    ) {
      continue;
    }
    visit(statement);
  }
  return violations;
}

export function valueImportSpecifiers(analysis, file) {
  const source = analysis.sources.get(file);
  if (source === undefined) return [];
  const sf = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true);
  const specifiers = [];
  for (const statement of sf.statements) {
    if (!ts.isImportDeclaration(statement) || !statement.importClause) continue;
    const clause = statement.importClause;
    const named = clause.namedBindings;
    const hasValueImport =
      !clause.isTypeOnly &&
      (clause.name !== undefined ||
        (named !== undefined &&
          (ts.isNamespaceImport(named) || named.elements.some((element) => !element.isTypeOnly))));
    if (hasValueImport && ts.isStringLiteral(statement.moduleSpecifier)) {
      specifiers.push(statement.moduleSpecifier.text);
    }
  }
  return specifiers;
}

export function typesOnlyModuleViolations(analysis, file) {
  const source = analysis.sources.get(file);
  if (source === undefined) return [`${file}: missing source`];
  const sf = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true);
  const violations = [];
  for (const statement of sf.statements) {
    if (ts.isInterfaceDeclaration(statement) || ts.isTypeAliasDeclaration(statement)) continue;
    if (
      ts.isExportDeclaration(statement) &&
      (statement.isTypeOnly || statement.moduleSpecifier !== undefined)
    ) {
      continue;
    }
    if (ts.isImportDeclaration(statement)) {
      const clause = statement.importClause;
      if (!clause) continue;
      const hasValueImport =
        !clause.isTypeOnly &&
        (clause.name !== undefined ||
          (clause.namedBindings !== undefined &&
            (ts.isNamespaceImport(clause.namedBindings) ||
              clause.namedBindings.elements.some((element) => !element.isTypeOnly))));
      if (!hasValueImport) continue;
    }
    violations.push(`${file}:${sf.getLineAndCharacterOfPosition(statement.getStart(sf)).line + 1}`);
  }
  return violations;
}

export function restrictedLayerViolations(analysis, restricted) {
  const violations = new Set();
  for (const [file, imports] of analysis.importsByFile) {
    const relative = file.slice("web/src/".length);
    if (!restricted.some((name) => relative.startsWith(`${name}/`))) continue;
    for (const edge of imports) {
      if (!edge.internal) continue;
      const target = edge.resolved ?? edge.candidate;
      if (!target) continue;
      const allowed = restricted.some(
        (name) => target === `web/src/${name}` || target.startsWith(`web/src/${name}/`),
      );
      if (!allowed) violations.add(`${file} -> ${edge.specifier}`);
    }
  }
  return [...violations].sort();
}

export function retiredClientReferences(analysis) {
  const files = new Set();
  for (const [file, imports] of analysis.importsByFile) {
    for (const edge of imports) {
      const target = edge.resolved ?? edge.candidate;
      const throughAlias = edge.specifier === "@/client" || edge.specifier.startsWith("@/client/");
      const throughPath =
        edge.internal &&
        target !== null &&
        (target === "web/src/client" || target.startsWith("web/src/client/"));
      if (throughAlias || throughPath) files.add(file);
    }
  }
  return [...files].sort();
}

export function retiredAliasReferences(analysis) {
  const files = new Set();
  for (const [file, imports] of analysis.importsByFile) {
    if (imports.some((edge) => edge.specifier.startsWith("~/"))) files.add(file);
  }
  return [...files].sort();
}

export function sonnerImportViolations(analysis) {
  const files = new Set();
  for (const [file, imports] of analysis.importsByFile) {
    if (imports.some((edge) => /^sonner(?:\/|$)/.test(edge.specifier))) files.add(file);
  }
  return [...files].sort();
}

export function singleOwnerSharedFiles(analysis, buckets, sharedBucketDirs) {
  const importersByTarget = new Map();
  for (const [importer, imports] of analysis.importsByFile) {
    if (isTestFile(importer)) continue;
    for (const edge of imports) {
      if (!edge.resolved || edge.resolved === importer) continue;
      const importers = importersByTarget.get(edge.resolved) ?? new Set();
      importers.add(importer);
      importersByTarget.set(edge.resolved, importers);
    }
  }

  const violations = [];
  for (const file of analysis.files) {
    if (isTestFile(file)) continue;
    const relative = file.slice("web/src/".length);
    if (!buckets.some((bucket) => relative.startsWith(`${bucket}/`))) continue;
    const featureOwners = new Set();
    for (const importer of importersByTarget.get(file) ?? []) {
      const owner = importer.slice("web/src/".length).split("/")[0];
      if (!sharedBucketDirs.has(owner)) featureOwners.add(owner);
    }
    if (featureOwners.size < 2) violations.push(file);
  }
  return violations.sort();
}

function matchesHome(file, home) {
  return home.endsWith("/") ? file.startsWith(home) : file === home;
}

function isAllowedPersistenceSchemaFile(file) {
  return CLIENT_PERSISTENCE_SCHEMA_HOMES.some((home) => matchesHome(file, home));
}

function isWireSchemaFile(file) {
  return matchesHome(file, WIRE_SCHEMA_ROOT);
}

function legacySchemaMap(legacyBaseline) {
  return new Map(
    Object.entries(legacyBaseline).map(([file, names]) => [normalizeFile(file), new Set(names)]),
  );
}

export function schemaOwnershipViolations(analysis, legacyBaseline = {}) {
  const legacy = legacySchemaMap(legacyBaseline);
  const violations = [];
  for (const [file, names] of analysis.schemaExports) {
    if (isTestFile(file) || isWireSchemaFile(file) || isAllowedPersistenceSchemaFile(file)) {
      continue;
    }
    for (const name of names) {
      if (!legacy.get(file)?.has(name)) violations.push(`${file}: ${name}`);
    }
  }
  return violations.sort();
}

export function staleSchemaBaselineEntries(analysis, legacyBaseline = {}) {
  const legacy = legacySchemaMap(legacyBaseline);
  const stale = [];
  for (const [file, names] of legacy) {
    const actual = analysis.schemaExports.get(file) ?? [];
    const eligible = !isWireSchemaFile(file) && !isAllowedPersistenceSchemaFile(file);
    for (const name of names) {
      if (!eligible || !actual.includes(name)) stale.push(`${file}: ${name}`);
    }
  }
  return stale.sort();
}

export function baselineCountViolations(actual, baseline) {
  const regressions = [];
  const stale = [];
  const files = [...new Set([...Object.keys(actual), ...Object.keys(baseline)])].sort();
  for (const file of files) {
    const count = actual[file] ?? 0;
    const allowed = baseline[file] ?? 0;
    if (count > allowed) regressions.push(`${file}: ${count} exceeds baseline ${allowed}`);
    else if (count < allowed) stale.push(`${file}: baseline ${allowed} is stale (actual ${count})`);
  }
  return { regressions, stale };
}

export function setBaselineViolations(actual, baseline) {
  const actualSet = actual instanceof Set ? actual : new Set(actual);
  const allowed = new Set(baseline);
  return {
    violations: [...actualSet].filter((entry) => !allowed.has(entry)).sort(),
    stale: [...allowed].filter((entry) => !actualSet.has(entry)).sort(),
  };
}

export function cyclicDirectoryCount(analysis) {
  return analysis.cyclicDirectoryCount;
}

export function cyclicDirectoryMembers(analysis) {
  return cyclicDirectoryComponentsFor(analysis.files, analysis.importsByFile).flat().sort();
}

const SHARED_HOME_DIRECTORIES = new Set([
  "ui",
  "platform",
  "protocol",
  "lib",
  "widgets",
  "components",
  "styles",
  "constants",
  "highlight",
]);

export function sharedHomeCycleViolations(analysis) {
  return cyclicDirectoryMembers(analysis)
    .filter((directory) => SHARED_HOME_DIRECTORIES.has(directory))
    .map((directory) => `web/src/${directory}`);
}

const WIDGET_LAYER_ALLOWED_DIRECTORIES = new Set([
  "ui",
  "platform",
  "lib",
  "widgets",
  "protocol",
  "styles",
  "constants",
]);

export function widgetsLayerViolations(analysis) {
  const violations = new Set();
  for (const [file, imports] of analysis.importsByFile) {
    if (isTestFile(file) || !file.startsWith("web/src/widgets/")) continue;
    for (const edge of imports) {
      if (!edge.internal) continue;
      const target = edge.resolved ?? edge.candidate;
      if (!target || !target.startsWith("web/src/")) continue;
      const directory = target.slice("web/src/".length).split("/")[0];
      if (WIDGET_LAYER_ALLOWED_DIRECTORIES.has(directory)) continue;
      violations.add(`${file} -> ${edge.specifier}`);
    }
  }
  return [...violations].sort();
}
