import { createRequire, registerHooks } from "node:module";
import { dirname, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const repoRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const require = createRequire(resolve(repoRoot, "web/package.json"));
const zodAotEntry = require.resolve("zod-aot");
const zodAotRoot = resolve(dirname(zodAotEntry), "..");

function patchRuntimeImport(emitter) {
  if (emitter.includes('sourceRelPath.endsWith(".js")')) {
    return emitter;
  }

  const before = 'let importPath = sourceRelPath.replace(/\\.[cm]?[jt]sx?$/, "");';
  const after =
    'let importPath = sourceRelPath.endsWith(".js")\n        ? sourceRelPath\n        : sourceRelPath.replace(/\\.[cm]?[jt]sx?$/, "");';
  if (!emitter.includes(before)) {
    throw new Error("zod-aot emitter shape changed; update the runtime import extension patch");
  }
  return emitter.replace(before, after);
}

function patchUnionOutput(discriminatedUnionEmitter) {
  if (
    discriminatedUnionEmitter.includes(
      "const needsOutputPropagation = ir.options.some(hasMutation);",
    )
  ) {
    return discriminatedUnionEmitter;
  }

  const importBefore = 'import { escapeString } from "../context.js";';
  const importAfter = 'import { escapeString, hasMutation } from "../context.js";';
  const outputFlagBefore = "const discKey = escapeString(ir.discriminator);\n    let code = emit `";
  const outputFlagAfter =
    "const discKey = escapeString(ir.discriminator);\n    const needsOutputPropagation = ir.options.some(hasMutation);\n    let code = emit `";
  const propagationBefore =
    "        ${g.visit(option, { input: objVar, output: objVar })}\n        break;`;";
  const propagationAfter =
    '        ${g.visit(option, { input: objVar, output: objVar })}\n        ${needsOutputPropagation ? `${g.output}=${objVar};` : ""}\n        break;`;';

  if (
    !discriminatedUnionEmitter.includes(importBefore) ||
    !discriminatedUnionEmitter.includes(outputFlagBefore) ||
    !discriminatedUnionEmitter.includes(propagationBefore)
  ) {
    throw new Error("zod-aot discriminated-union emitter shape changed; update the output patch");
  }

  return discriminatedUnionEmitter
    .replace(importBefore, importAfter)
    .replace(outputFlagBefore, outputFlagAfter)
    .replace(propagationBefore, propagationAfter);
}

// The switch emitter stringifies discriminator values and skips nested unions.
// Keep its fast path for direct string tags only. Other branches still compile
// through zod-aot's sequential union path, including their literal checks.
function patchDiscriminatorMapping(extractor) {
  const before = "if (def.discriminator) {";
  const after = `if (def.discriminator && def.options.every((option) => {
        const field = option._zod.def.shape?.[def.discriminator]?._zod.def;
        return field?.type === "literal" && field.values.every((value) => typeof value === "string");
    })) {`;
  if (extractor.includes(after)) return extractor;
  if (!extractor.includes(before)) {
    throw new Error("zod-aot union extractor changed; update the discriminator mapping patch");
  }
  return extractor.replace(before, after);
}

// Load the three patched modules in memory even when worktrees share the same install.
const patches = new Map(
  [
    ["dist/cli/emitter.js", patchRuntimeImport],
    ["dist/core/codegen/schemas/discriminated-union.js", patchUnionOutput],
    ["dist/core/extract/extractors/union.js", patchDiscriminatorMapping],
  ].map(([path, patch]) => [pathToFileURL(resolve(zodAotRoot, path)).href, patch]),
);
const hooks = registerHooks({
  load(url, context, nextLoad) {
    const result = nextLoad(url, context);
    const patch = patches.get(url);
    if (!patch) return result;
    return { ...result, source: patch(Buffer.from(result.source).toString()) };
  },
});

const [{ discoverSchemas }, { compileSchemas }, { generateCompiledFileContent }] =
  await Promise.all([
    import(pathToFileURL(resolve(zodAotRoot, "dist/discovery.js")).href),
    import(pathToFileURL(resolve(zodAotRoot, "dist/core/pipeline.js")).href),
    import(pathToFileURL(resolve(zodAotRoot, "dist/cli/emitter.js")).href),
  ]).finally(() => hooks.deregister());

export async function compileValidation(source, runtimeImportPath) {
  const schemas = await discoverSchemas(source, { cacheBust: true });
  if (schemas.length === 0) throw new Error("No zod-aot compile() exports found in " + source);
  const compiled = compileSchemas(schemas, { mode: "inline" });
  return generateCompiledFileContent(compiled, runtimeImportPath, { zodCompat: false });
}
