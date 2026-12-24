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

function exportedSchemaNames(sf) {
  const names = [];
  for (const statement of sf.statements) {
    if (!ts.isVariableStatement(statement)) continue;
    const isExported = statement.modifiers?.some(
      (modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword,
    );
    if (!isExported) continue;
    for (const declaration of statement.declarationList.declarations) {
      if (
        ts.isIdentifier(declaration.name) &&
        declaration.name.text.length > "Schema".length &&
        declaration.name.text.endsWith("Schema")
      ) {
        names.push(declaration.name.text);
      }
    }
  }
  return names.sort();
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

function cyclicDirectoryCountFor(files, importsByFile) {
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
  let cyclicDirectories = 0;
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
    if (component.length > 1) cyclicDirectories += component.length;
  };

  for (const directory of [...directories].sort()) {
    if (!indices.has(directory)) connect(directory);
  }
  return cyclicDirectories;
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
