import { execFileSync } from "node:child_process";
import { copyFileSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { builtinModules, createRequire } from "node:module";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import ts from "typescript";

const root = fileURLToPath(new URL("../", import.meta.url));
const webRequire = createRequire(new URL("../web/package.json", import.meta.url));
const { build } = webRequire("esbuild");
const output = join(root, "sdk/dist");
const entry = join(root, "sdk/index.ts");

rmSync(output, { recursive: true, force: true });
execFileSync(process.execPath, ["scripts/generate-validation-aot.mjs"], {
  cwd: root,
  stdio: ["ignore", "ignore", "inherit"],
});

const { metafile } = await build({
  entryPoints: [entry],
  outfile: join(output, "index.js"),
  absWorkingDir: root,
  tsconfig: join(root, "web/tsconfig.json"),
  bundle: true,
  minify: true,
  format: "esm",
  target: "node22",
  platform: "node",
  banner: {
    js: 'import { createRequire } from "node:module"; const require = createRequire(import.meta.url);',
  },
  metafile: true,
});

const packagesWithLicenses = new Set(["base64-js", "tweetnacl", "zod"]);
const included = new Set();
for (const input of Object.keys(metafile.inputs)) {
  const pkg = input.match(/(?:^|\/)node_modules\/((?:@[^/]+\/)?[^/]+)/)?.[1];
  if (!pkg) continue;
  if (!packagesWithLicenses.has(pkg)) throw new Error(`Unexpected SDK dependency ${pkg}`);
  included.add(pkg);
}
for (const { imports } of Object.values(metafile.outputs)) {
  for (const { path } of imports) {
    if (!path.startsWith("node:") && !builtinModules.includes(path)) {
      throw new Error(`Unexpected SDK runtime import ${path}`);
    }
  }
}

const licenseDir = join(output, "licenses");
mkdirSync(licenseDir);
for (const pkg of included) {
  const license = join(dirname(webRequire.resolve(`${pkg}/package.json`)), "LICENSE");
  copyFileSync(license, join(licenseDir, `${pkg}.txt`));
}
copyFileSync(join(root, "LICENSE"), join(licenseDir, "BySpace.txt"));

for (const name of ["index", "agent-types"]) {
  const source = join(root, "sdk", name + ".ts");
  const { outputText, diagnostics } = ts.transpileDeclaration(readFileSync(source, "utf8"), {
    fileName: source,
    compilerOptions: { module: ts.ModuleKind.ESNext, isolatedDeclarations: true },
    reportDiagnostics: true,
  });
  if (diagnostics?.length) {
    throw new Error(
      ts.formatDiagnosticsWithColorAndContext(diagnostics, {
        getCanonicalFileName: (file) => file,
        getCurrentDirectory: () => root,
        getNewLine: () => "\n",
      }),
    );
  }
  writeFileSync(join(output, name + ".d.ts"), outputText);
}
