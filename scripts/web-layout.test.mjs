import assert from "node:assert/strict";
import { existsSync, readFileSync, readdirSync, statSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";

// web/src has these kinds of directory, and the kind is a rule:
//
//   ui/        vendored shadcn originals. `npx shadcn add` overwrites them, so an app dependency
//              here is silently reverted the next time a component is added.
//   platform/  web stand-ins for the RN/Expo APIs the app was ported from. A stand-in that knows
//              about a feature is no longer a stand-in.
//   daemon/    the app's connection to a daemon: the driver, its transports and the E2EE channel.
//              Every feature reaches a daemon through this one directory, so it is named rather
//              than anonymous, and the name says what it connects to.
//   <feature>/ everything else, free to import each other.
//
// Both restricted kinds may use npm packages, themselves, and each other (a media query or a
// clipboard call is a primitive, not a feature). Neither may reach a feature directory.
//
// oxlint's no-restricted-imports cannot express this: it supports positive glob patterns only, so
// the rule would have to enumerate every feature directory and would silently pass a new one.
// Enumerating the two restricted roots instead means a new feature directory is covered on arrival.

const repoRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const srcRoot = "web/src";
const RESTRICTED = ["ui", "platform"];
const DAEMON_LAYER = "daemon";
// The directory the daemon-connection layer used to be. It was named for the app being the
// daemon's client; the app reaches a daemon through a connection, and the directory says so.
const RETIRED_DAEMON_LAYER = "client";

// Module specifiers only. A bare "@/..." inside a string literal is data — the app suggests home
// paths like "~/dev" and parses file links, and those must not be read as imports.
const SPECIFIER =
  /(?:\bfrom\s*|\bimport\s*|\bimport\(\s*|\bvi\.mock\(\s*|\brequire\(\s*)["'](@\/[^"']+)["']/g;

// The working tree, not `git ls-files`: a violation in a file that is not committed yet must fail
// here too, otherwise the guard only catches it after the commit that introduced it.
function trackedSources() {
  const out = [];
  const walk = (dir) => {
    for (const entry of readdirSync(join(repoRoot, dir))) {
      const relative = `${dir}/${entry}`;
      if (statSync(join(repoRoot, relative)).isDirectory()) walk(relative);
      else if (/\.(ts|tsx)$/.test(entry)) out.push(relative);
    }
  };
  walk(srcRoot);
  return out;
}

test("ui/ and platform/ do not depend on feature directories", () => {
  const violations = [];
  for (const file of trackedSources()) {
    const relative = file.slice(`${srcRoot}/`.length);
    const role = RESTRICTED.find((name) => relative.startsWith(`${name}/`));
    if (!role) continue;
    const source = readFileSync(join(repoRoot, file), "utf8");
    for (const [, spec] of source.matchAll(SPECIFIER)) {
      const target = spec.slice("@/".length);
      const allowed = RESTRICTED.some((name) => target === name || target.startsWith(`${name}/`));
      if (!allowed) violations.push(`${file} -> ${spec}`);
    }
  }
  assert.deepEqual(
    violations,
    [],
    `ui/ and platform/ may only import npm packages, ui/ and platform/:\n${violations.join("\n")}`,
  );
});

test("the daemon-connection layer is daemon/, and nothing imports the retired client/", () => {
  // One directory owns the connection to a daemon. A second one, or the old name coming back,
  // means a feature can talk to a daemon without going through the layer every other feature uses.
  assert.ok(
    existsSync(join(repoRoot, srcRoot, DAEMON_LAYER)),
    `${srcRoot}/${DAEMON_LAYER} is missing; the daemon-connection layer lives there`,
  );
  assert.ok(
    !existsSync(join(repoRoot, srcRoot, RETIRED_DAEMON_LAYER)),
    `${srcRoot}/${RETIRED_DAEMON_LAYER} is back; the daemon-connection layer is ${srcRoot}/${DAEMON_LAYER}`,
  );

  const retired = `@/${RETIRED_DAEMON_LAYER}`;
  const stragglers = trackedSources().filter((file) =>
    new RegExp(`["']${retired}(?:/|["'])`).test(readFileSync(join(repoRoot, file), "utf8")),
  );
  assert.deepEqual(
    stragglers,
    [],
    `these files still import through ${retired}:\n${stragglers.join("\n")}`,
  );
});

test("the app resolves through one alias", () => {
  // `~/` was the second root of the pre-merge layout. Two aliases meant an import said which tree
  // a module came from, which stopped being true once the trees were merged.
  const stragglers = trackedSources().filter((file) =>
    /(?:\bfrom\s*|\bimport\s*|\bimport\(\s*|\bvi\.mock\(\s*)["']~\//.test(
      readFileSync(join(repoRoot, file), "utf8"),
    ),
  );
  assert.deepEqual(
    stragglers,
    [],
    `these files still import through ~/: \n${stragglers.join("\n")}`,
  );

  const vite = readFileSync(join(repoRoot, "web/vite.config.ts"), "utf8");
  const tsconfig = readFileSync(join(repoRoot, "web/tsconfig.json"), "utf8");
  assert.match(vite, /find: \/\^@\\\//, "vite should alias @/");
  assert.doesNotMatch(vite, /\^~\\\//, "vite should not alias ~/");
  assert.ok(tsconfig.includes('"@/*": ["./src/*"]'), "tsconfig @/* should point at src");
  assert.doesNotMatch(tsconfig, /"~\/\*"/, "tsconfig should not declare ~/*");
});

test("shadcn CLI installs into the vendored root", () => {
  // components.json is where `npx shadcn add` writes. If it points anywhere else, the next added
  // component lands outside ui/ and the vendored rule stops covering it.
  const config = JSON.parse(readFileSync(join(repoRoot, "web/components.json"), "utf8"));
  assert.equal(config.aliases.ui, "@/ui");
  assert.equal(config.aliases.utils, "@/lib/utils");
  for (const [name, target] of Object.entries(config.aliases)) {
    assert.ok(target.startsWith("@/"), `components.json alias ${name} should use @/: ${target}`);
  }
});

// docs/design.md §4, §13, §14:
// - Spinners are <Spinner /> from @/ui/spinner, never ad-hoc animate-spin classes in feature files.
// - Buttons are <Button> from @/ui/button, and status pills use semantic status tokens
//   (status-success, status-warning, status-danger, destructive) rather than Tailwind palette ramps.
const RAW_BUTTON_EXEMPT = new Set([
  "web/src/agent-stream/chat-outline/rail.tsx",
  "web/src/agent-stream/message.tsx",
  "web/src/components/import-session-sheet.tsx",
  "web/src/composer/context-window-meter.tsx",
  "web/src/git/commits-section/commit-row.tsx",
  "web/src/git/pull-request-panel/pane.tsx",
  "web/src/hosts/add-host-method-modal.tsx",
  "web/src/markdown/renderer.tsx",
  "web/src/panels/new-tab-panel.tsx",
  "web/src/panels/setup-panel.tsx",
  "web/src/projects/project-settings-screen.tsx",
  "web/src/projects/projects-screen.tsx",
  "web/src/provider-selection/model-browser.tsx",
  "web/src/schedules/cadence-editor.tsx",
  "web/src/screens/agent-list.tsx",
  "web/src/screens/new-workspace-screen.tsx",
  "web/src/screens/open-project-screen.tsx",
  "web/src/screens/workspace/workspace-desktop-tabs-row.tsx",
  "web/src/screens/workspace/workspace-screen.tsx",
  "web/src/settings/appearance-page.tsx",
  "web/src/settings/host-page.tsx",
  "web/src/settings/settings-screen.tsx",
  "web/src/sidebar/list-parts.tsx",
  "web/src/sidebar/meta-row.tsx",
  "web/src/sidebar/sidebar-host-filter.tsx",
  "web/src/sidebar/workspace-list.tsx",
]);

const PALETTE_STATUS_EXEMPT = new Set([
  "web/src/components/import-session-sheet.tsx",
  "web/src/components/rename-modal.tsx",
  "web/src/composer/context-window-meter.tsx",
  "web/src/composer/index.tsx",
  "web/src/file-pane/conflict-alert.tsx",
  "web/src/panels/agent-panel.tsx",
  "web/src/panels/setup-panel.tsx",
  "web/src/projects/project-settings-screen.tsx",
  "web/src/schedules/cadence-editor.tsx",
  "web/src/schedules/schedule-form-sheet.tsx",
  "web/src/screens/workspace/workspace-scripts-button.tsx",
  "web/src/settings/host-page.tsx",
  "web/src/settings/settings-screen.tsx",
  "web/src/tunnels/tunnels-screen.tsx",
]);

test("feature files use <Spinner />, <Button>, and semantic status tokens (docs/design.md §14)", () => {
  const spinViolations = [];
  const buttonViolations = [];
  const paletteViolations = [];

  for (const file of trackedSources()) {
    if (file.startsWith("web/src/ui/") || /\.(test|spec)\.(ts|tsx)$/.test(file)) continue;
    const source = readFileSync(join(repoRoot, file), "utf8");
    if (/\banimate-spin\b/.test(source)) {
      spinViolations.push(file);
    }
    if (!RAW_BUTTON_EXEMPT.has(file) && /<button\b/.test(source)) {
      buttonViolations.push(file);
    }
    if (
      !PALETTE_STATUS_EXEMPT.has(file) &&
      /\b(?:text|bg|border)-(?:emerald|amber|red|green|yellow)-[0-9]{2,3}\b/.test(source)
    ) {
      paletteViolations.push(file);
    }
  }

  assert.deepEqual(
    spinViolations,
    [],
    `use <Spinner /> from @/ui/spinner instead of animate-spin:\n${spinViolations.join("\n")}`,
  );
  assert.deepEqual(
    buttonViolations,
    [],
    `use <Button> from @/ui/button instead of raw <button> (docs/design.md §4, §14):\n${buttonViolations.join("\n")}`,
  );
  assert.deepEqual(
    paletteViolations,
    [],
    `use semantic status tokens (text-status-success, text-status-warning, text-destructive) instead of Tailwind color palette utilities (docs/design.md §13, §14):\n${paletteViolations.join("\n")}`,
  );
});

test("app toasts go through the toast host, never a second renderer (docs/design.md §11)", () => {
  const violations = [];
  for (const file of trackedSources()) {
    const source = readFileSync(join(repoRoot, file), "utf8");
    if (
      /(?:\bfrom\s*|\bimport\s*|\bimport\(\s*|\bvi\.mock\(\s*|\brequire\(\s*)["']sonner(?:\/[^"']*)?["']/.test(
        source,
      )
    ) {
      violations.push(file);
    }
  }
  assert.deepEqual(
    violations,
    [],
    `use useToast() from @/contexts/toast-context instead of importing a second Sonner renderer:\n${violations.join("\n")}`,
  );
});

// Grandfathered JSDOM / @testing-library/react test files (docs/testing.md "Two test categories").
// Files may only leave this list; new tests use ports/adapters or real Playwright E2E.
const JSDOM_TEST_EXEMPT = new Set([
  "web/src/agent-skills/use-agent-skills.test.tsx",
  "web/src/agent-stream/chat-outline/use-chat-outline.test.tsx",
  "web/src/agent-stream/strategy-web.test.tsx",
  "web/src/agent-stream/use-stream-history-window.test.tsx",
  "web/src/app/compact-explorer-sidebar-host.test.tsx",
  "web/src/app/use-global-new-workspace-action.test.tsx",
  "web/src/app/workspace-shortcut-targets-subscriber.test.tsx",
  "web/src/assistant-file-links/use-file-link.test.tsx",
  "web/src/attachments/attachment-lightbox.test.tsx",
  "web/src/chief/chief-mission-panel.test.tsx",
  "web/src/components/import-session-sheet.test.tsx",
  "web/src/components/rename-modal.test.tsx",
  "web/src/composer/agent-controls/control.test.tsx",
  "web/src/composer/agent-controls/option-control.test.tsx",
  "web/src/composer/diff-stat-pill.test.tsx",
  "web/src/composer/draft/create-flow.test.ts",
  "web/src/composer/draft/input-draft.live.test.tsx",
  "web/src/composer/forge-auto-attach.test.tsx",
  "web/src/composer/pi-background-terminal.test.tsx",
  "web/src/composer/tracks.test.tsx",
  "web/src/git/checkout-status-cache.test.ts",
  "web/src/lib/overlay-root.test.tsx",
  "web/src/panels/use-agent-attention-clear.test.tsx",
  "web/src/projects/project-remove-modal.test.tsx",
  "web/src/projects/projects-screen.test.tsx",
  "web/src/review/surface.test.tsx",
  "web/src/runtime/host-runtime-statuses.test.ts",
  "web/src/schedules/use-schedule-form-model.test.tsx",
  "web/src/screens/new-workspace/project-picker.test.tsx",
  "web/src/screens/workspace/use-mounted-tab-set.test.ts",
  "web/src/screens/workspace/workspace-pane-content.test.tsx",
  "web/src/screens/workspace/workspace-tab-trailing-accessory.test.tsx",
  "web/src/settings/acp-onboarding-copy-prompt.test.tsx",
  "web/src/settings/chief-routing-section.test.tsx",
  "web/src/settings/daemon-lifecycle-section.test.tsx",
  "web/src/settings/daemon-update-card.test.tsx",
  "web/src/settings/device-hosts-page.test.tsx",
  "web/src/sidebar/sidebar-callout.test.tsx",
  "web/src/sidebar/workspace-list.test.tsx",
  "web/src/utils/confirm-dialog.test.ts",
]);

test("new web tests do not introduce JSDOM or @testing-library/react (docs/testing.md)", () => {
  const violations = [];
  for (const file of trackedSources()) {
    if (!/\.(test|spec)\.(ts|tsx)$/.test(file) || JSDOM_TEST_EXEMPT.has(file)) continue;
    const source = readFileSync(join(repoRoot, file), "utf8");
    if (/@vitest-environment\s+jsdom\b|@testing-library\/react\b/.test(source)) {
      violations.push(file);
    }
  }
  assert.deepEqual(
    violations,
    [],
    `new tests must not use JSDOM or @testing-library/react (docs/testing.md):\n${violations.join("\n")}`,
  );
});

const WEB_HYGIENE_BASELINE = JSON.parse(
  readFileSync(join(repoRoot, "scripts/web-hygiene-baseline.json"), "utf8"),
);

function countMatches(source, patterns) {
  return patterns.reduce((total, pattern) => total + (source.match(pattern)?.length ?? 0), 0);
}

test("new eslint-disable suppressions are not added (docs/coding-standards.md)", () => {
  const baseline = WEB_HYGIENE_BASELINE.eslintDisable;
  const violations = [];
  for (const file of trackedSources()) {
    const source = readFileSync(join(repoRoot, file), "utf8");
    const count = countMatches(source, [/eslint-disable/g]);
    const allowed = baseline[file] ?? 0;
    if (count > allowed) {
      violations.push(`${file}: ${count} eslint-disable comment(s), baseline allows ${allowed}`);
    }
  }
  assert.deepEqual(
    violations,
    [],
    `fix the issue instead of adding eslint-disable suppressions; baseline may only shrink:\n${violations.join("\n")}`,
  );
});

test("new web tests do not mock module exports with vi.mock or vi.hoisted (docs/testing.md)", () => {
  const baseline = WEB_HYGIENE_BASELINE.viMock;
  const violations = [];
  for (const file of trackedSources()) {
    if (!isTestFile(file)) continue;
    const source = readFileSync(join(repoRoot, file), "utf8");
    const count = countMatches(source, [/\bvi\.mock\s*\(/g, /\bvi\.hoisted\s*\(/g]);
    const allowed = baseline[file] ?? 0;
    if (count > allowed) {
      violations.push(`${file}: ${count} vi.mock/vi.hoisted call(s), baseline allows ${allowed}`);
    }
  }
  assert.deepEqual(
    violations,
    [],
    `write tests through ports/adapters or real E2E instead of vi.mock/vi.hoisted; baseline may only shrink:\n${violations.join("\n")}`,
  );
});

test("new unsafe type assertions are not added (docs/coding-standards.md Types)", () => {
  const baseline = WEB_HYGIENE_BASELINE.typeAssertions;
  const violations = [];
  for (const file of trackedSources()) {
    const source = readFileSync(join(repoRoot, file), "utf8");
    const count = countMatches(source, [/\bas\s+unknown\s+as\b/g, /\bas\s+never\b/g]);
    const allowed = baseline[file] ?? 0;
    if (count > allowed) {
      violations.push(`${file}: ${count} unsafe assertion(s), baseline allows ${allowed}`);
    }
  }
  assert.deepEqual(
    violations,
    [],
    `use real protocol/runtime types instead of new as unknown as / as never assertions:\n${violations.join("\n")}`,
  );
});

test("protocol Zod schema exports live in web/src/protocol/messages.ts", () => {
  const allowed = new Map(
    Object.entries(WEB_HYGIENE_BASELINE.protocolSchemaExports).map(([file, names]) => [
      file,
      new Set(names),
    ]),
  );
  const violations = [];
  for (const file of trackedSources()) {
    if (isTestFile(file) || file === "web/src/protocol/messages.ts") continue;
    const source = readFileSync(join(repoRoot, file), "utf8");
    const names = [...source.matchAll(/export const ([A-Za-z0-9_]+Schema)\s*=/g)].map(
      (match) => match[1],
    );
    for (const name of names) {
      if (!allowed.get(file)?.has(name)) violations.push(`${file}: ${name}`);
    }
  }
  assert.deepEqual(
    violations,
    [],
    `declare new protocol schemas in web/src/protocol/messages.ts (do not add schema exports elsewhere):\n${violations.join("\n")}`,
  );
});

// Shared buckets hold cross-domain modules; a helper used by one feature belongs beside it.
const SHARED_BUCKET_DIRS = new Set([
  "components",
  "utils",
  "lib",
  "ui",
  "platform",
  "protocol",
  "types",
  "daemon",
]);

function sourceModuleKeys(file) {
  const modulePath = file.slice("web/src/".length).replace(/\.(ts|tsx)$/, "");
  if (modulePath === "index") return [""];
  if (modulePath.endsWith("/index")) return [modulePath, modulePath.slice(0, -"/index".length)];
  return [modulePath];
}

function isTestFile(file) {
  return /\.(test|spec)\.(ts|tsx)$/.test(file);
}

function moduleTargetsByKey(sources) {
  const moduleTargets = new Map();
  for (const file of sources) {
    for (const key of sourceModuleKeys(file)) {
      const targets = moduleTargets.get(key) ?? [];
      targets.push(file);
      moduleTargets.set(key, targets);
    }
  }
  return moduleTargets;
}

function importersByModuleTarget(sources, moduleTargets) {
  const importersByTarget = new Map();
  for (const importer of sources) {
    if (isTestFile(importer)) continue;
    const source = readFileSync(join(repoRoot, importer), "utf8");
    for (const match of source.matchAll(SPECIFIER)) {
      const spec = match[1];
      if (!spec.startsWith("@/components/") && !spec.startsWith("@/utils/")) continue;
      const key = spec.slice("@/".length).replace(/\.(ts|tsx)$/, "");
      for (const target of moduleTargets.get(key) ?? []) {
        if (target === importer) continue;
        const importers = importersByTarget.get(target) ?? new Set();
        importers.add(importer);
        importersByTarget.set(target, importers);
      }
    }
  }
  return importersByTarget;
}

function featureOwnersForSharedFile(file, importersByTarget) {
  const featureDirs = new Set();
  for (const importer of importersByTarget.get(file) ?? []) {
    const owner = importer.slice("web/src/".length).split("/")[0];
    if (!SHARED_BUCKET_DIRS.has(owner)) featureDirs.add(owner);
  }
  return featureDirs;
}

test("new components/ and utils/ modules are shared by more than one feature", () => {
  const allowed = new Set(WEB_HYGIENE_BASELINE.sharedModules);
  const sources = trackedSources();
  const importersByTarget = importersByModuleTarget(sources, moduleTargetsByKey(sources));
  const violations = [];
  for (const file of sources) {
    const relative = file.slice("web/src/".length);
    if (!relative.startsWith("components/") && !relative.startsWith("utils/")) continue;
    if (isTestFile(file) || allowed.has(file)) continue;
    const featureDirs = featureOwnersForSharedFile(file, importersByTarget);
    if (featureDirs.size < 2) {
      violations.push(
        `${file}: imported by ${featureDirs.size} feature(s) [${[...featureDirs].join(", ")}]`,
      );
    }
  }
  assert.deepEqual(
    violations,
    [],
    `move single-owner modules beside their feature; components/ and utils/ only hold cross-domain modules:\n${violations.join("\n")}`,
  );
});

test("page-level destructive buttons use outline, not ghost/destructive chrome (docs/design.md §3)", () => {
  const baseline = WEB_HYGIENE_BASELINE.destructiveButtons;
  const violations = [];
  for (const file of trackedSources()) {
    if (!file.endsWith(".tsx") || isTestFile(file) || file.startsWith("web/src/ui/")) continue;
    const source = readFileSync(join(repoRoot, file), "utf8");
    const buttons = [];
    for (const match of source.matchAll(/<Button\b[^>]*>/g)) {
      const tag = match[0];
      if (!/\btext-destructive\b/.test(tag)) continue;
      const variant = tag.match(/\bvariant="([^"]+)"/)?.[1];
      if (variant === "outline" || variant === "destructive") continue;
      buttons.push(tag.replace(/\s+/g, " ").slice(0, 120));
    }
    const allowed = baseline[file] ?? 0;
    if (buttons.length > allowed) {
      violations.push(
        `${file}: ${buttons.length} non-outline destructive button(s), allowed ${allowed}`,
      );
    }
  }
  assert.deepEqual(
    violations,
    [],
    `destructive-colored row actions use <Button variant="outline">; keep destructive styling inside confirmDialog:\n${violations.join("\n")}`,
  );
});
