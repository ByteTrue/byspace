// Build-host only. Audit the exports being embedded, never the entire npm lock.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  copyFileSync,
  lstatSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  writeFileSync,
} from "node:fs";
import { checkPinnedNotices, pinnedNotice, expoHelmetNotice } from "./npm-notices.mjs";
import { basename, join, relative, resolve } from "node:path";
import { brotliDecompressSync, gunzipSync } from "node:zlib";
import { fileURLToPath } from "node:url";

const read = (f) => readFileSync(f, "utf8");
const json = (f) => JSON.parse(read(f));
const hash = (f) => createHash("sha256").update(readFileSync(f)).digest("hex");
const go = (...args) =>
  execFileSync("go", args, {
    encoding: "utf8",
    env: { ...process.env, GOPROXY: "off", GOTOOLCHAIN: "local" },
  }).trim();
const name = "BySpace-windows-x64-local";
const contents = ["byspace.exe", "LICENSE", "THIRD-PARTY.txt", "install.md", "install.zh-CN.md"];
const targets = ["web", "desktop"];

function checkExport(target, dir) {
  const base = "internal/" + target + "/bundle/dist";
  const pending = new Set(
    readdirSync(base, { recursive: true }).filter((f) => lstatSync(join(base, f)).isFile()),
  );
  for (const path of readdirSync(dir, { recursive: true })) {
    const file = join(dir, path);
    if (lstatSync(file).isDirectory()) continue;
    if (!lstatSync(file).isFile()) throw Error("Unexpected export entry " + path);
    let bytes = readFileSync(file);
    if (target === "web" && path === "index.html") {
      const html = read(join(base, path));
      const hint = html.match(
        /<script>window\.__[A-Z]+_INITIAL_DAEMON_CONNECTION__=__BYSPACE_HINT_JSON__<\/script>/,
      )?.[0];
      if (!hint) throw Error("Missing bootstrap placeholder");
      bytes = Buffer.from(bytes.toString().replace("</head>", hint + "</head>"));
    }
    const variants = pending.has(path)
      ? [[path, (b) => b]]
      : [
          [path + ".gz", gunzipSync],
          [path + ".br", brotliDecompressSync],
        ];
    for (const [key, decode] of variants) {
      if (!pending.delete(key) || !bytes.equals(decode(readFileSync(join(base, key)))))
        throw Error("Rebuild " + target + " export: " + path);
    }
  }
  if (pending.size) throw Error("Unaccounted embedded files: " + [...pending].join(", "));
}

const licenseFile = /^(?:licen[cs]e|copying|notice|copyright)(?:[.-]|$)/i;
function texts(dir) {
  return readdirSync(dir)
    .sort()
    .filter((f) => licenseFile.test(f) && lstatSync(join(dir, f)).isFile())
    .map((f) => f + "\n" + read(join(dir, f)).trim());
}

export function collectNotices(dir) {
  const packages = new Map();
  const locked = json("package-lock.json").packages;
  const graphs = {};
  const helmetTargets = [];
  const localInputs = new Set();
  for (const target of targets) {
    const output = join(dir, target);
    execFileSync(
      process.execPath,
      [
        resolve("node_modules/expo/bin/cli"),
        "export",
        "--platform",
        "web",
        "--output-dir",
        output,
        "--max-workers",
        "2",
      ],
      {
        stdio: "inherit",
        cwd: "packages/app",
        env: {
          ...process.env,
          EXPO_NO_TELEMETRY: "1",
          EXPO_OFFLINE: "1",
          EXPO_NO_DOTENV: "1",
          BYSPACE_NOTICE_GRAPH: basename(dir),
          BYSPACE_WEB_PLATFORM: target === "desktop" ? "electron" : "",
        },
      },
    );
    checkExport(target, output);
    const modules = json(join(dir, target + "-modules.json"));
    graphs[target] = modules.length;
    if (modules.includes("../../node_modules/expo-router/vendor/react-helmet-async/lib/index.js")) {
      helmetTargets.push(target);
    }
    for (const p of modules) {
      const root = p.match(/^.*node_modules\/(?:@[^/]+\/)?[^/]+/)?.[0];
      if (!root) {
        localInputs.add(p);
        continue;
      }
      const folder = resolve("packages/app", root);
      if (!packages.has(folder)) packages.set(folder, new Set());
      packages.get(folder).add(target);
    }
  }
  const entries = [];
  const sections = [];
  function add(component, files, extra = {}) {
    if (!files.length || files.some((x) => x.trim().length < 40))
      throw Error("Review notices for " + component);
    entries.push({ component, ...extra });
    sections.push("=== " + component + " ===\n" + files.join("\n\n"));
  }
  for (const [folder, used] of [...packages].sort(([a], [b]) => a.localeCompare(b))) {
    const pkg = json(join(folder, "package.json"));
    const files = texts(folder);
    const record = { kind: "npm", targets: [...used], license: pkg.license };
    if (!files.some((x) => /^(licen[cs]e|copying)/i.test(x))) {
      const path = relative(".", folder).replaceAll("\\", "/");
      const notice = pinnedNotice(pkg.name + "@" + pkg.version, locked[path], pkg.license);
      record.packagePath = path;
      record.provenance = notice.provenance;
      if (notice.review) record.review = notice.review;
      files.push(notice.text);
    }
    add(pkg.name + "@" + pkg.version, files, record);
  }
  if (
    !entries.some((x) => x.component.startsWith("katex@")) ||
    !entries.some((x) => x.component.startsWith("expo-router@"))
  )
    throw Error("Missing embedded asset owners");
  if (helmetTargets.length !== targets.length) throw Error("Recheck Expo vendored dependencies");
  const helmet = expoHelmetNotice();
  add(helmet.component, [helmet.text], { ...helmet.record, targets: helmetTargets });
  // KaTeX code is MIT, but its 20 fonts have separate OFL 1.1 terms.
  // Reserved names come from the matching 0.16.47 font name records.
  const fontLicense = read("third_party/katex-fonts.LICENSE");
  if (!entries.some((e) => e.component === "katex@0.16.47"))
    throw Error("Recheck KaTeX font terms");
  add("KaTeX fonts 0.16.47", [fontLicense], { kind: "fonts", license: "OFL-1.1" });
  // Workspace imports do not pass through node_modules. Account for
  // forks and vendored grammars that have independent licenses.
  const localPackages = new Set(
    [...localInputs].filter((p) => p.startsWith("../")).map((p) => p.split("/")[1]),
  );
  for (const pkg of [...localPackages].sort()) {
    if (!/^[a-z0-9-]+$/.test(pkg)) throw Error("Review workspace import");
    const path = join("packages", pkg);
    const meta = json(join(path, "package.json"));
    const files = texts(path);
    if (pkg === "react-native-enriched-markdown") files.push(read(join(path, "COPY-ICON-LICENSE")));
    add(meta.name + "@" + meta.version, files, {
      kind: "workspace",
      license: meta.license,
    });
  }
  const grammar = "src/file-panels/source/editor/language/grammars/";
  for (const lang of ["astro", "hcl"]) {
    if (localInputs.has(grammar + lang + "/parser.ts")) {
      add("codemirror-lang-" + lang + "@0.2.0", texts(join("packages/app", grammar, lang)), {
        kind: "grammar",
      });
    }
  }
  return { graphs, entries, sections, add };
}

export function stagePortable(dir, exe, version, audit, flags) {
  const info = go("version", "-m", exe);
  const revision = info.match(/vcs.revision=([0-9a-f]{40})/)?.[1];
  if (
    !revision ||
    !info.includes("GOARCH=amd64") ||
    !info.includes("GOOS=windows") ||
    !info.includes("-tags=desktop,production,byspace_tts")
  )
    throw Error("Wrong build target");
  const deps = go(
    "list",
    ...flags,
    "-deps",
    "-f",
    "{{if and .Module (not .Module.Main)}}{{.Module.Path}}\t{{.Module.Version}}\t{{.Module.Dir}}{{end}}",
    "./cmd/byspace",
  );
  const closure = new Set(
    info
      .split(/\r?\n/)
      .filter((x) => x.includes("\tdep\t"))
      .map((x) => x.split("\t").slice(2, 4).join("@")),
  );
  for (const row of [...new Set(deps.split(/\r?\n/).filter(Boolean))].sort()) {
    const [mod, v, folder] = row.split("\t");
    const key = mod + "@" + v;
    if (!closure.delete(key)) throw Error("Module mismatch: " + key);
    audit.add(key, texts(folder), { kind: "go" });
    if (mod === "github.com/wailsapp/go-webview2")
      audit.add("WebView2 loader", texts(join(folder, "webviewloader")));
    if (mod === "github.com/wailsapp/wails/v3")
      audit.add(
        "Wails internal WebView2 loader",
        texts(join(folder, "internal/webview2/webviewloader")),
      );
  }
  if (closure.size) throw Error("Unmapped binary modules: " + [...closure]);
  audit.add("Go runtime " + go("env", "GOVERSION"), texts(go("env", "GOROOT")));
  audit.add("sherpa-onnx-win-x64@1.12.28", [read("third_party/sherpa-onnx.LICENSE")]);
  audit.add("ONNX Runtime", [
    read("third_party/onnxruntime.LICENSE"),
    read("third_party/onnxruntime.NOTICE"),
  ]);
  for (const local of ["ghostty-vt", "rsc-markdown"])
    audit.add(local, [read("third_party/" + local + ".LICENSE")]);
  const vt = json("third_party/ghostty-vt/VERSION");
  if (hash("third_party/ghostty-vt/ghostty-vt.wasm") !== vt.sha256)
    throw Error("Ghostty payload mismatch");
  const stage = join(dir, name);
  mkdirSync(stage);
  copyFileSync(exe, join(stage, "byspace.exe"));
  copyFileSync("LICENSE", join(stage, "LICENSE"));
  for (const lang of ["", ".zh-CN"])
    copyFileSync("public-docs/installation" + lang + ".md", join(stage, "install" + lang + ".md"));
  writeFileSync(
    join(stage, "THIRD-PARTY.txt"),
    [
      "BySpace is derived from PASEO by Mohamed Boudra and contributors (Apache-2.0).",
      "Modified Windows Go/Wails local evaluation build. See LICENSE. Review manifest before redistribution.",
      ...audit.sections,
    ].join("\n\n"),
  );
  const manifest = {
    version,
    revision,
    modified: info.includes("vcs.modified=true"),
    target: "windows/amd64",
    distribution: "local evaluation only",
    review: [
      "Confirm original notices for flagged npm packages, KaTeX fonts, bundled assets and nested third-party code before redistribution.",
    ],
    ghostty: vt.version,
    graphs: audit.graphs,
    components: audit.entries,
    sha256: Object.fromEntries(contents.map((file) => [file, hash(join(stage, file))])),
  };
  writeFileSync(join(stage, "manifest.json"), JSON.stringify(manifest, null, 2) + "\n");
  verifyPortable(stage);
  return join(stage, "byspace.exe");
}

export function verifyPortable(stage) {
  const allowed = [...contents, "manifest.json"].sort();
  if (JSON.stringify(readdirSync(stage).sort()) !== JSON.stringify(allowed))
    throw Error("Unexpected portable layout");
  for (const file of allowed)
    if (!lstatSync(join(stage, file)).isFile()) throw Error("Expected regular file: " + file);
  const m = json(join(stage, "manifest.json"));
  for (const file of contents)
    if (m.sha256[file] !== hash(join(stage, file))) throw Error("Checksum mismatch: " + file);
  if (
    m.distribution !== "local evaluation only" ||
    m.target !== "windows/amd64" ||
    !targets.every((t) => m.graphs[t] > 0)
  )
    throw Error("Invalid inventory");
  const binary = go("version", "-m", join(stage, "byspace.exe"));
  if (!binary.includes("-tags=desktop,production,byspace_tts"))
    throw Error("Missing native speech synthesis");
  if (
    !/^[0-9a-f]{40}$/.test(m.revision) ||
    !binary.includes("vcs.revision=" + m.revision) ||
    !binary.includes("vcs.modified=" + m.modified)
  )
    throw Error("Build metadata mismatch");
  const modules = m.components
    .filter((x) => x.kind === "go")
    .map((x) => x.component)
    .sort();
  const actual = binary
    .split(/\r?\n/)
    .filter((x) => x.includes("\tdep\t"))
    .map((x) => x.split("\t").slice(2, 4).join("@"))
    .sort();
  if (!actual.length || JSON.stringify(modules) !== JSON.stringify(actual))
    throw Error("Incomplete module list");
  verifyNotices(m, read(join(stage, "THIRD-PARTY.txt")));
}

function verifyNotices(m, notices) {
  const names = new Set(m.components.map((c) => c.component));
  for (const required of [
    "KaTeX fonts 0.16.47",
    "ghostty-vt",
    "rsc-markdown",
    "WebView2 loader",
    "Wails internal WebView2 loader",
    "sherpa-onnx-win-x64@1.12.28",
    "ONNX Runtime",
  ])
    if (!names.has(required)) throw Error("Missing " + required);
  const headers = Array.from(notices.matchAll(/^=== (.+) ===$/gm), (match) => match[1]);
  if (JSON.stringify(headers) !== JSON.stringify(m.components.map((x) => x.component)))
    throw Error("Notice inventory differs");
  const helmet = expoHelmetNotice();
  const vendored = m.components.filter((c) => c.component === helmet.component);
  if (
    vendored.length !== 1 ||
    !targets.every((t) => vendored[0].targets.includes(t)) ||
    !Object.entries(helmet.record).every(([k, v]) => vendored[0][k] === v) ||
    !notices.includes("=== " + helmet.component + " ===\n" + helmet.text)
  )
    throw Error("Incorrect Expo fork notice");
  checkPinnedNotices(m.components, notices, json("package-lock.json").packages);
  for (const target of targets)
    if (!m.components.some((c) => c.kind === "npm" && c.targets.includes(target)))
      throw Error("Missing frontend graph");
}
if (process.argv[1] === fileURLToPath(import.meta.url)) verifyPortable(process.argv[2]);
