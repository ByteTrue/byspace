// Offline evidence for the exact npm versions whose archives lack a LICENSE.
// URLs are attribution only. Never fetch them while building or verifying.
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { isDeepStrictEqual } from "node:util";

const root = new URL("../third_party/npm/", import.meta.url);
const pins = JSON.parse(readFileSync(new URL("sources.json", root), "utf8"));
const missing =
  "MIT declared in package metadata. No standalone license or copyright notice found at this revision. Confirm with the maintainer before redistribution.";

export function pinnedNotice(component, lock, license) {
  const pin = pins[component];
  if (
    !pin ||
    license !== "MIT" ||
    !lock ||
    lock.integrity !== pin.integrity ||
    lock.version !== component.slice(component.lastIndexOf("@") + 1)
  ) {
    throw Error("Review npm license and locked package: " + component);
  }
  const { file, ...provenance } = pin;
  const prefix =
    "npm metadata: " +
    pin.registry +
    "\nUpstream: " +
    pin.source +
    "\n" +
    (pin.confirmation
      ? "Maintainer confirmation for earlier versions: " + pin.confirmation + "\n"
      : "");
  if (!file) {
    return { provenance, review: missing, text: prefix + missing };
  }
  const text = readFileSync(new URL(file, root), "utf8").replaceAll("\r\n", "\n");
  if (createHash("sha256").update(text).digest("hex") !== pin.sha256) {
    throw Error("Changed upstream notice: " + component);
  }
  return { provenance, text: prefix + text };
}

export function checkPinnedNotices(components, notices, packages) {
  const seen = new Set();
  const sections = notices.split(/^=== .+ ===\n/gm);
  for (const [i, entry] of components.entries()) {
    if (!pins[entry.component] && !entry.provenance) continue;
    const path = entry.packagePath;
    const id = entry.component;
    if (seen.has(path) || !path?.endsWith("node_modules/" + id.slice(0, id.lastIndexOf("@")))) {
      throw Error("Invalid npm package location: " + id);
    }
    seen.add(path);
    const expected = pinnedNotice(id, packages[path], entry.license);
    if (
      !isDeepStrictEqual(entry.provenance, expected.provenance) ||
      entry.review !== expected.review ||
      sections[i + 1]?.trimEnd() !== expected.text.trimEnd()
    ) {
      throw Error("Incorrect npm notice: " + id);
    }
  }
}

export function expoHelmetNotice() {
  const dir = new URL("../node_modules/expo-router/vendor/react-helmet-async/", import.meta.url);
  const load = (file) => readFileSync(new URL(file, dir), "utf8");
  const pkg = JSON.parse(load("package_original.json"));
  const license = load("LICENSE");
  const changes = load("vendor.md").trim();
  const parent = "expo-router@57.0.28";
  const source = "https://github.com/staylor/react-helmet-async";
  const licenseSHA256 = createHash("sha256").update(license).digest("hex");
  if (
    pkg.name !== "react-helmet-async" ||
    pkg.version !== "2.0.4" ||
    pkg.license !== "Apache-2.0" ||
    !changes.includes(source) ||
    !changes.includes("react-dom") ||
    licenseSHA256 !== "c358ea82eed53098b2ee0913e1de8243c69d45862e11c48614db47fd5889d947"
  ) {
    throw Error("Recheck Expo Router fork");
  }
  const directory = "vendor/react-helmet-async";
  return {
    component: pkg.name + "@" + pkg.version,
    record: {
      kind: "vendored",
      parent,
      directory,
      source,
      license: pkg.license,
      modified: true,
      licenseSHA256,
    },
    text: parent + "/" + directory + " (modified fork, Apache-2.0)\n" + changes + "\n\n" + license,
  };
}
