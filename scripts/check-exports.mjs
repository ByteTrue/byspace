// The tracked bundle placeholders allow Go-only development without Expo.
import { statSync } from "node:fs";

for (const target of process.argv.slice(2)) {
  const index = new URL(`../internal/${target}/bundle/dist/index.html`, import.meta.url);
  const stat = statSync(index, { throwIfNoEntry: false });
  if (!stat?.isFile() || !stat.size) {
    const build = target === "desktop" ? "build:desktop" : "build:web";
    console.error(`Missing ${target} Expo export. Run npm run ${build} before reusing assets.`);
    process.exit(1);
  }
}
