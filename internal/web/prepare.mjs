// Only the build host needs Node. Embed the Expo export, never the dev server.
import { cp, mkdir, readFile, readdir, rm, unlink, writeFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { COMPRESS_EXTENSIONS, compressFile } from "../../scripts/precompress-assets.mjs";

const here = path.dirname(fileURLToPath(import.meta.url));
const desktop = process.argv[2] === "desktop";
const input = path.resolve(
  here,
  desktop ? "../../packages/app/dist-desktop" : "../../packages/app/dist",
);
const output = path.join(here, desktop ? "../desktop/bundle/dist" : "bundle/dist");
const html = await readFile(path.join(input, "index.html"), "utf8");
if (!html.includes("/_expo/static/")) throw new Error("Run the Expo build:web export first");
const entries = await readdir(input, { recursive: true, withFileTypes: true });
const files = entries.filter((entry) => entry.isFile());
if (entries.some((entry) => entry.isSymbolicLink()))
  throw new Error("Unexpected symlink in Expo export");

await rm(output, { recursive: true, force: true });
await mkdir(output, { recursive: true });
let hint;
for (const entry of files) {
  const source = path.join(entry.parentPath, entry.name);
  const name = path.relative(input, source);
  if (name === "index.html") continue;
  if (!desktop && name.endsWith(".js") && !hint) {
    // Use the exact bootstrap contract in the exported client.
    hint = (await readFile(source, "utf8")).match(/__[A-Z]+_INITIAL_DAEMON_CONNECTION__/)?.[0];
  }
  const target = path.join(output, name);
  await cp(source, target);
  if (COMPRESS_EXTENSIONS.has(path.extname(name)) && !name.endsWith(".html")) {
    await compressFile(target, { brotliQuality: 5 });
    // Identity requests can be streamed from gzip. Avoid a third, raw copy.
    await unlink(target);
  }
}
if (!desktop && !hint)
  throw new Error("Expo export does not consume the initial daemon connection");
await writeFile(
  path.join(output, "index.html"),
  desktop
    ? html
    : html.replace("</head>", `<script>window.${hint}=__BYSPACE_HINT_JSON__</script></head>`),
);
console.log(`Prepared ${files.length} Expo assets for byspace`);
