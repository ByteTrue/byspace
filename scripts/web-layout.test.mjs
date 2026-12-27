import assert from "node:assert/strict";
import { existsSync, readFileSync, readdirSync, statSync } from "node:fs";
import { dirname, extname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";

import {
  SOURCE_EXTENSIONS,
  analyzeWebSources,
  baselineCountViolations,
  cyclicDirectoryCount,
  cyclicDirectoryMembers,
  isTestFile,
  navigationStoreImportViolations,
  restrictedLayerViolations,
  retiredAliasReferences,
  retiredClientReferences,
  runtimeLayerViolations,
  schemaOwnershipViolations,
  setBaselineViolations,
  sharedHomeCycleViolations,
  singleOwnerSharedFiles,
  sonnerImportViolations,
  staleSchemaBaselineEntries,
  topLevelCallViolations,
  typesOnlyModuleViolations,
  valueImportSpecifiers,
  widgetsLayerViolations,
} from "./web-layout-surface.mjs";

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

// The working tree, not `git ls-files`: a violation in a file that is not committed yet must fail
// here too, otherwise the guard only catches it after the commit that introduced it.
function readSources(root = srcRoot) {
  const sources = new Map();
  const walk = (dir) => {
    for (const entry of readdirSync(join(repoRoot, dir))) {
      const relative = `${dir}/${entry}`;
      if (statSync(join(repoRoot, relative)).isDirectory()) walk(relative);
      else if (SOURCE_EXTENSIONS.includes(extname(entry))) {
        sources.set(relative, readFileSync(join(repoRoot, relative), "utf8"));
      }
    }
  };
  walk(root);
  return sources;
}

let cachedAnalysis;
function repoAnalysis() {
  cachedAnalysis ??= analyzeWebSources(readSources());
  return cachedAnalysis;
}

function trackedSources() {
  return repoAnalysis().files;
}

test("ui/ and platform/ do not depend on feature directories", () => {
  const violations = restrictedLayerViolations(repoAnalysis(), RESTRICTED);
  assert.deepEqual(
    violations,
    [],
    `ui/ and platform/ may only import npm packages, ui/ and platform/ (including relative and .js/.mjs imports):\n${violations.join("\n")}`,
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

  const stragglers = retiredClientReferences(repoAnalysis());
  assert.deepEqual(
    stragglers,
    [],
    `these files still import through @/${RETIRED_DAEMON_LAYER}:\n${stragglers.join("\n")}`,
  );
});

test("runtime depends on the transport/state core, not business features", () => {
  const violations = runtimeLayerViolations(repoAnalysis());
  assert.deepEqual(
    violations,
    [],
    `runtime/ production modules consume feature behaviour through injected callbacks, not reverse imports:\n${violations.join("\n")}`,
  );
});

test("runtime layer guard catches aliased and relative feature imports", () => {
  const analysis = syntheticSources({
    "runtime/host-runtime.ts":
      'import { send } from "@/composer/actions";\nimport { helper } from "../hooks/use-archive-agent";',
    "runtime/directory-sync/index.ts":
      'import { store } from "@/stores/session-store";\nimport { setup } from "@/stores/workspace-setup-store";',
    "stores/session-store.ts": "export const store = 1;",
    "runtime/host-runtime.test.ts": 'import { send } from "@/composer/actions";',
  });

  assert.deepEqual(runtimeLayerViolations(analysis), [
    "web/src/runtime/directory-sync/index.ts -> @/stores/workspace-setup-store",
    "web/src/runtime/host-runtime.ts -> ../hooks/use-archive-agent",
    "web/src/runtime/host-runtime.ts -> @/composer/actions",
  ]);
});

test("stream types stay separate from stream parsing", () => {
  const violations = typesOnlyModuleViolations(repoAnalysis(), "web/src/types/stream.ts");
  assert.deepEqual(
    violations,
    [],
    `web/src/types/stream.ts holds stream types only; keep parsing in web/src/timeline/stream.ts:\n${violations.join("\n")}`,
  );
  const synthetic = syntheticSources({
    "types/stream.ts":
      'import { parser } from "@/panels/parser";\nexport type Item = { text: string };\nexport function parse() { return parser; }',
  });
  assert.deepEqual(typesOnlyModuleViolations(synthetic, "web/src/types/stream.ts"), [
    "web/src/types/stream.ts:1",
    "web/src/types/stream.ts:3",
  ]);
});

test("workspace route state has no import-time evaluation or app/panels reverse imports", () => {
  const analysis = repoAnalysis();
  const navigationStoreFile = "web/src/stores/navigation-active-workspace-store/index.ts";
  const importViolations = navigationStoreImportViolations(analysis);
  assert.deepEqual(
    importViolations,
    [],
    `navigation-active-workspace-store must not import app/ or panels/:\n${importViolations.join("\n")}`,
  );
  const evaluationViolations = topLevelCallViolations(
    analysis,
    navigationStoreFile,
    "hydrateLastWorkspaceSelection",
  );
  assert.deepEqual(
    evaluationViolations,
    [],
    `workspace selection hydration starts from the app bootstrap, not module evaluation:\n${evaluationViolations.join("\n")}`,
  );
  const synthetic = syntheticSources({
    "stores/navigation-active-workspace-store/index.ts":
      'import { helper } from "@/app/helper";\nimport { row } from "@/panels/row";\nvoid hydrateLastWorkspaceSelection();',
  });
  assert.deepEqual(navigationStoreImportViolations(synthetic), [
    "web/src/stores/navigation-active-workspace-store/index.ts -> @/app/helper",
    "web/src/stores/navigation-active-workspace-store/index.ts -> @/panels/row",
  ]);
  assert.deepEqual(
    topLevelCallViolations(
      synthetic,
      "web/src/stores/navigation-active-workspace-store/index.ts",
      "hydrateLastWorkspaceSelection",
    ),
    ["web/src/stores/navigation-active-workspace-store/index.ts:3"],
  );
});

test("workspace layout, focus, and viewed timelines meet through a port binding", () => {
  const analysis = repoAnalysis();
  const presenceFile = "web/src/screens/workspace/workspace-presence.ts";
  const forbiddenImports = valueImportSpecifiers(analysis, presenceFile).filter(
    (specifier) =>
      specifier.startsWith("@/runtime/") ||
      specifier === "@/stores/session-store" ||
      specifier === "@/stores/workspace-layout-store",
  );
  assert.deepEqual(
    forbiddenImports,
    [],
    `workspace presence publishes through ports instead of importing global stores/runtime:\n${forbiddenImports.join("\n")}`,
  );
  const screenSource = analysis.sources.get("web/src/screens/workspace/workspace-screen.tsx") ?? "";
  const directCoupling = [
    "viewedTimelineSync",
    "prepareAgentTimeline",
    "setFocusedAgentId",
    "setFocusedTerminalId",
    "useVisibleAgentIds",
  ].filter((name) => new RegExp(`\\b${name}\\b`).test(screenSource));
  assert.deepEqual(
    directCoupling,
    [],
    `workspace-screen wires layout/focus/timeline through use-workspace-presence:\n${directCoupling.join("\n")}`,
  );
});

test("widgets may depend only on shared homes, ui and platform (no reverse feature dependencies)", () => {
  const violations = widgetsLayerViolations(repoAnalysis());
  assert.deepEqual(
    violations,
    [],
    `widgets/ may only import ui/, platform/, lib/, widgets/, protocol/, styles/, or constants/:\n${violations.join("\n")}`,
  );
  const synthetic = syntheticSources({
    "widgets/warning.tsx": 'import { rule } from "@/sidebar/state";',
    "widgets/local.tsx": 'import { thing } from "../git/thing";',
    "widgets/ok.tsx":
      'import { Button } from "@/ui/button";\nimport { helper } from "@/lib/helper";',
    "sidebar/state.ts": "export const rule = 1;",
    "git/thing.ts": "export const thing = 1;",
    "ui/button.tsx": "export const Button = 1;",
    "lib/helper.ts": "export const helper = 1;",
  });
  assert.deepEqual(widgetsLayerViolations(synthetic), [
    "web/src/widgets/local.tsx -> ../git/thing",
    "web/src/widgets/warning.tsx -> @/sidebar/state",
  ]);
});

test("shared homes stay outside cross-layer directory cycles", () => {
  const analysis = repoAnalysis();
  const violations = sharedHomeCycleViolations(analysis);
  assert.deepEqual(
    violations,
    [],
    `shared homes must not participate in directory cycles:\n${violations.join("\n")}`,
  );
  const cyclic = cyclicDirectoryMembers(analysis);
  assert.ok(!cyclic.includes("widgets"));
  assert.ok(!cyclic.includes("components"));
  const synthetic = syntheticSources({
    "widgets/warning.tsx": 'import { panel } from "@/composer/panel";',
    "composer/panel.tsx": 'import { Widget } from "@/widgets/warning";',
  });
  assert.deepEqual(sharedHomeCycleViolations(synthetic), ["web/src/widgets"]);
});

test("the app resolves through one alias", () => {
  // `~/` was the second root of the pre-merge layout. Two aliases meant an import said which tree
  // a module came from, which stopped being true once the trees were merged.
  const stragglers = retiredAliasReferences(repoAnalysis());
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
  "web/src/screens/import-session-sheet.tsx",
  "web/src/composer/context-window-meter.tsx",
  "web/src/git/commits-section/commit-row.tsx",
  "web/src/git/pull-request-panel/pane.tsx",
  "web/src/hosts/add-host-method-modal.tsx",
  "web/src/markdown/renderer.tsx",
  "web/src/panels/new-tab-panel.tsx",
  "web/src/projects/projects-screen.tsx",
  "web/src/provider-selection/model-browser.tsx",
  "web/src/screens/agent-list.tsx",
  "web/src/screens/open-project-screen.tsx",
  "web/src/settings/host-page.tsx",
  "web/src/settings/settings-screen.tsx",
  "web/src/sidebar/meta-row.tsx",
]);

const PALETTE_STATUS_EXEMPT = new Set([
  "web/src/screens/import-session-sheet.tsx",
  "web/src/components/rename-modal.tsx",
  "web/src/composer/context-window-meter.tsx",
  "web/src/file-pane/conflict-alert.tsx",
  "web/src/panels/setup-panel.tsx",
  "web/src/projects/project-settings-screen.tsx",
  "web/src/schedules/schedule-form-sheet.tsx",
  "web/src/screens/workspace/workspace-scripts-button.tsx",
]);

test("feature files use <Spinner />, <Button>, and semantic status tokens (docs/design.md §14)", () => {
  const spinViolations = [];
  const buttonViolations = [];
  const paletteViolations = [];

  for (const file of trackedSources()) {
    if (file.startsWith("web/src/ui/") || isTestFile(file)) continue;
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
  const violations = sonnerImportViolations(repoAnalysis());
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
  "web/src/screens/import-session-sheet.test.tsx",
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
    if (!isTestFile(file) || JSDOM_TEST_EXEMPT.has(file)) continue;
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

// Shared buckets hold cross-domain modules; a helper used by one feature belongs beside it.
const SHARED_BUCKET_DIRS = new Set([
  "components",
  "utils",
  "hooks",
  "lib",
  "ui",
  "platform",
  "protocol",
  "types",
  "daemon",
]);

function assertCountBaseline(category, actual, baseline, instruction) {
  const { regressions, stale } = baselineCountViolations(actual, baseline);
  assert.deepEqual(regressions, [], `${instruction}:\n${regressions.join("\n")}`);
  assert.deepEqual(
    stale,
    [],
    `${category} baseline has stale entries; lower scripts/web-hygiene-baseline.json:\n${stale.join("\n")}`,
  );
}

test("new eslint-disable suppressions are not added (docs/coding-standards.md)", () => {
  const actual = {};
  for (const file of trackedSources()) {
    const count = countMatches(readFileSync(join(repoRoot, file), "utf8"), [/eslint-disable/g]);
    if (count > 0) actual[file] = count;
  }
  assertCountBaseline(
    "eslintDisable",
    actual,
    WEB_HYGIENE_BASELINE.eslintDisable,
    "fix the issue instead of adding eslint-disable suppressions",
  );
});

test("new web tests do not mock module exports with vi.mock or vi.hoisted (docs/testing.md)", () => {
  const actual = {};
  for (const file of trackedSources()) {
    if (!isTestFile(file)) continue;
    const count = countMatches(readFileSync(join(repoRoot, file), "utf8"), [
      /\bvi\.mock\s*\(/g,
      /\bvi\.hoisted\s*\(/g,
    ]);
    if (count > 0) actual[file] = count;
  }
  assertCountBaseline(
    "viMock",
    actual,
    WEB_HYGIENE_BASELINE.viMock,
    "write tests through ports/adapters or real E2E instead of vi.mock/vi.hoisted",
  );
});

test("E2E specs use the typed daemon connection and domain clients", () => {
  for (const [file, source] of readSources("web/e2e")) {
    assert.doesNotMatch(source, /\bconnection(?:\.\w+)?\s+as\s+(?:unknown\s+as|never)\b/i, file);
  }
});

test("new unsafe type assertions are not added (docs/coding-standards.md Types)", () => {
  const actual = {};
  for (const file of trackedSources()) {
    const count = countMatches(readFileSync(join(repoRoot, file), "utf8"), [
      /\bas\s+unknown\s+as\b/g,
      /\bas\s+never\b/g,
    ]);
    if (count > 0) actual[file] = count;
  }
  assertCountBaseline(
    "typeAssertions",
    actual,
    WEB_HYGIENE_BASELINE.typeAssertions,
    "use real protocol/runtime types instead of new as unknown as / as never assertions",
  );
});

test("wire protocol schemas stay under web/src/protocol/ and client persistence schemas have their own homes", () => {
  const analysis = repoAnalysis();
  const legacy = WEB_HYGIENE_BASELINE.clientPersistenceSchemaExports;
  const violations = schemaOwnershipViolations(analysis, legacy);
  assert.deepEqual(
    violations,
    [],
    `wire protocol schemas belong under web/src/protocol/ (domain modules allowed); client persistence schemas belong under stores/, panels/, runtime/replica-cache/, types/host-connection.ts, or the legacy baseline:\n${violations.join("\n")}`,
  );
  const stale = staleSchemaBaselineEntries(analysis, legacy);
  assert.deepEqual(
    stale,
    [],
    `clientPersistenceSchemaExports has stale entries; remove or relocate them:\n${stale.join("\n")}`,
  );
});

test("components/, utils/, and hooks/ modules are shared by more than one feature", () => {
  const { violations, stale } = setBaselineViolations(
    singleOwnerSharedFiles(repoAnalysis(), ["components", "utils", "hooks"], SHARED_BUCKET_DIRS),
    WEB_HYGIENE_BASELINE.sharedModules,
  );
  assert.deepEqual(
    violations,
    [],
    `move single-owner modules beside their feature; components/, utils/, and hooks/ only hold cross-domain modules:\n${violations.join("\n")}`,
  );
  assert.deepEqual(
    stale,
    [],
    `sharedModules baseline has stale entries; remove them:\n${stale.join("\n")}`,
  );
});

test("pure re-export modules are not added (docs/coding-standards.md)", () => {
  const actual = repoAnalysis().pureReExports.filter((file) => !isTestFile(file));
  const { violations, stale } = setBaselineViolations(actual, WEB_HYGIENE_BASELINE.pureReExports);
  assert.deepEqual(
    violations,
    [],
    `import from the source instead of adding a pure re-export module:\n${violations.join("\n")}`,
  );
  assert.deepEqual(
    stale,
    [],
    `pureReExports baseline has stale entries; remove them:\n${stale.join("\n")}`,
  );
});

test("directory SCC stays at the recorded non-increasing baseline", () => {
  const actual = cyclicDirectoryCount(repoAnalysis());
  const baseline = WEB_HYGIENE_BASELINE.directoryScc;
  assert.equal(
    typeof baseline,
    "number",
    "scripts/web-hygiene-baseline.json must record directoryScc",
  );
  assert.ok(
    actual <= baseline,
    `web/src directory cycles grew from ${baseline} to ${actual} cyclic directories`,
  );
  assert.ok(
    actual >= baseline,
    `directoryScc baseline ${baseline} is stale (actual ${actual}); lower scripts/web-hygiene-baseline.json`,
  );
});

test("hard-coded web exemption lists contain no stale entries", () => {
  const stale = [];
  const sourceOf = (file) => {
    if (!existsSync(join(repoRoot, file))) return null;
    return readFileSync(join(repoRoot, file), "utf8");
  };
  for (const file of RAW_BUTTON_EXEMPT) {
    const source = sourceOf(file);
    if (source === null || !/<button\b/.test(source)) stale.push(`RAW_BUTTON_EXEMPT: ${file}`);
  }
  for (const file of PALETTE_STATUS_EXEMPT) {
    const source = sourceOf(file);
    if (
      source === null ||
      !/\b(?:text|bg|border)-(?:emerald|amber|red|green|yellow)-[0-9]{2,3}\b/.test(source)
    ) {
      stale.push(`PALETTE_STATUS_EXEMPT: ${file}`);
    }
  }
  for (const file of JSDOM_TEST_EXEMPT) {
    const source = sourceOf(file);
    if (
      source === null ||
      !/@vitest-environment\s+jsdom\b|@testing-library\/react\b/.test(source)
    ) {
      stale.push(`JSDOM_TEST_EXEMPT: ${file}`);
    }
  }
  assert.deepEqual(
    stale,
    [],
    `remove stale entries from hard-coded exemption lists:\n${stale.join("\n")}`,
  );
});

test("page-level destructive buttons use outline, not ghost/destructive chrome (docs/design.md §3)", () => {
  const actual = {};
  for (const file of trackedSources()) {
    if (!file.endsWith(".tsx") || isTestFile(file) || file.startsWith("web/src/ui/")) continue;
    const source = readFileSync(join(repoRoot, file), "utf8");
    let count = 0;
    for (const match of source.matchAll(/<Button\b[^>]*>/g)) {
      const tag = match[0];
      if (!/\btext-destructive\b/.test(tag)) continue;
      const variant = tag.match(/\bvariant="([^"]+)"/)?.[1];
      if (variant === "outline" || variant === "destructive") continue;
      count += 1;
    }
    if (count > 0) actual[file] = count;
  }
  assertCountBaseline(
    "destructiveButtons",
    actual,
    WEB_HYGIENE_BASELINE.destructiveButtons,
    'destructive-colored row actions use <Button variant="outline">; keep destructive styling inside confirmDialog',
  );
});

function syntheticSources(files) {
  return analyzeWebSources(
    Object.entries(files).map(([file, source]) => [`web/src/${file}`, source]),
  );
}

test("layout analysis resolves relative paths and scans .js/.mjs sources", () => {
  const analysis = syntheticSources({
    "ui/button.tsx": 'import { button } from "../composer/foo.js";',
    "ui/legacy.js": 'import { button } from "@/composer/foo";',
    "ui/aliased.ts": 'import { button } from "@/ui/../composer/foo";',
    "platform/widget.mjs": 'import { button } from "../composer/foo.mjs";',
    "composer/foo.ts": "export const button = 1;",
    "composer/foo.mts": "export const button = 2;",
    "app/legacy.ts": 'import { button } from "../client/foo";',
    "client/foo.ts": "export const button = 1;",
    "app/old-alias.mjs": 'const loaded = import("~/legacy/foo");',
  });

  assert.ok(analysis.files.includes("web/src/ui/legacy.js"));
  assert.ok(analysis.files.includes("web/src/platform/widget.mjs"));
  assert.deepEqual(restrictedLayerViolations(analysis, ["ui", "platform"]), [
    "web/src/platform/widget.mjs -> ../composer/foo.mjs",
    "web/src/ui/aliased.ts -> @/ui/../composer/foo",
    "web/src/ui/button.tsx -> ../composer/foo.js",
    "web/src/ui/legacy.js -> @/composer/foo",
  ]);
  assert.deepEqual(retiredClientReferences(analysis), ["web/src/app/legacy.ts"]);
  assert.deepEqual(retiredAliasReferences(analysis), ["web/src/app/old-alias.mjs"]);
});

test("hooks/ files need more than one feature owner, including relative imports", () => {
  const analysis = syntheticSources({
    "hooks/use-multi.ts": 'import { single } from "./use-single";\nexport const multi = single;',
    "hooks/use-single.ts": "export const single = 1;",
    "alpha/a.ts": 'import { multi } from "../hooks/use-multi.js";',
    "beta/b.ts": 'import { multi } from "@/hooks/use-multi";',
    "gamma/g.ts": 'import { single } from "../hooks/use-single";',
  });

  assert.deepEqual(
    singleOwnerSharedFiles(analysis, ["components", "utils", "hooks"], SHARED_BUCKET_DIRS),
    ["web/src/hooks/use-single.ts"],
  );
});

test("pure re-export modules are found across TypeScript and JavaScript files", () => {
  const analysis = syntheticSources({
    "alpha/index.ts":
      '// a barrel\nexport { one } from "./one";\nexport type { Two } from "./two";',
    "beta/index.ts": 'export * from "./x";',
    "gamma/index.ts": 'export { one } from "./one";\nexport const local = 1;',
    "delta/index.js": 'export { x } from "./x.js";',
    "epsilon/index.mjs": 'import "./side.mjs";\nexport { x } from "./x.mjs";',
  });

  assert.deepEqual(analysis.pureReExports, [
    "web/src/alpha/index.ts",
    "web/src/beta/index.ts",
    "web/src/delta/index.js",
  ]);
});

test("wire schemas may split under protocol/ while client persistence schemas keep their homes", () => {
  const analysis = syntheticSources({
    "protocol/messages.ts": "export const WireSchema = z.object({});",
    "protocol/schedules/rpc.ts": "export const ScheduleSchema = z.object({});",
    "stores/draft.ts": "export const DraftSchema = z.object({});",
    "panels/file.ts": "export const FileSchema = z.object({});",
    "runtime/replica-cache/index.ts": "export const CacheSchema = z.object({});",
    "types/host-connection.ts": "export const HostsSchema = z.object({});",
    "schedules/feature.ts": "export const LocalSchema: z.ZodType<X> = z.object({});",
    "components/foo.ts": "export const FooSchema = z.object({});",
  });

  const legacy = { "web/src/schedules/feature.ts": ["LocalSchema"] };
  assert.deepEqual(schemaOwnershipViolations(analysis, legacy), [
    "web/src/components/foo.ts: FooSchema",
  ]);
  assert.deepEqual(schemaOwnershipViolations(analysis, {}), [
    "web/src/components/foo.ts: FooSchema",
    "web/src/schedules/feature.ts: LocalSchema",
  ]);
  assert.deepEqual(
    staleSchemaBaselineEntries(analysis, {
      ...legacy,
      "web/src/schedules/gone.ts": ["GoneSchema"],
      "web/src/stores/draft.ts": ["DraftSchema"],
    }),
    ["web/src/schedules/gone.ts: GoneSchema", "web/src/stores/draft.ts: DraftSchema"],
  );
});

test("schema ownership only counts runtime schema exports across declaration, clause, alias, default, and re-export forms", () => {
  const analysis = syntheticSources({
    "protocol/wire.ts": "export const WireSchema = z.object({});",
    "protocol/function.ts": "export function ProtocolFunctionSchema() { return z.object({}); }",
    "features/const.ts": "export const ConstSchema = z.object({});",
    "features/let.ts": "export let LetSchema = z.object({});",
    "features/function.ts": "export function FunctionSchema() { return z.object({}); }",
    "features/class.ts": "export class ClassSchema { static schema = z.object({}); }",
    "features/clause.ts": "const ClauseSchema = z.object({});\nexport { ClauseSchema };",
    "features/alias.ts": "const AliasBase = z.object({});\nexport { AliasBase as AliasSchema };",
    "features/local-alias.ts":
      "const LocalAliasSchema = z.object({});\nexport { LocalAliasSchema as localAlias };",
    "features/default.ts": "const DefaultSchema = z.object({});\nexport default DefaultSchema;",
    "features/default-function.ts":
      "export default function DefaultFunctionSchema() { return z.object({}); }",
    "features/default-anonymous.ts": "export default z.object({});",
    "features/default-value.ts": "const value = 1;\nexport default value;",
    "features/default-component.tsx": "export default function App() { return null; }",
    "features/reexport.ts": 'export { WireSchema } from "@/protocol/wire";',
    "features/reexport-alias.ts":
      'export { WireSchema as ReexportedSchema } from "@/protocol/wire";',
    "features/forwarded.ts":
      'import { WireSchema } from "@/protocol/wire";\nexport { WireSchema };',
    "features/forwarded-alias.ts":
      'import { WireSchema as ImportedSchema } from "@/protocol/wire";\nexport { ImportedSchema as ForwardedSchema };',
    "features/forwarded-default.ts":
      'import { WireSchema } from "@/protocol/wire";\nexport default WireSchema;',
    "features/type-alias.ts": "export type TypeSchema = z.infer<typeof WireSchema>;",
    "features/interface.ts": "export interface InterfaceSchema { value: string }",
    "features/type-clause.ts":
      "type ClauseTypeSchema = z.infer<typeof WireSchema>;\nexport { ClauseTypeSchema };",
    "features/type-import.ts":
      'import type { WireSchema } from "@/protocol/wire";\nexport { WireSchema };',
    "features/type-reexport.ts": 'export type { WireSchema } from "@/protocol/wire";',
    "features/type-element.ts": 'export { type WireSchema } from "@/protocol/wire";',
    "features/declared.ts": "export declare const DeclaredSchema: z.ZodType;",
  });

  assert.deepEqual(
    [...analysis.schemaExports.entries()],
    [
      ["web/src/features/alias.ts", ["AliasSchema"]],
      ["web/src/features/class.ts", ["ClassSchema"]],
      ["web/src/features/clause.ts", ["ClauseSchema"]],
      ["web/src/features/const.ts", ["ConstSchema"]],
      ["web/src/features/default-anonymous.ts", ["default"]],
      ["web/src/features/default-function.ts", ["DefaultFunctionSchema"]],
      ["web/src/features/default.ts", ["DefaultSchema"]],
      ["web/src/features/function.ts", ["FunctionSchema"]],
      ["web/src/features/let.ts", ["LetSchema"]],
      ["web/src/features/local-alias.ts", ["LocalAliasSchema"]],
      ["web/src/features/reexport-alias.ts", ["ReexportedSchema"]],
      ["web/src/features/reexport.ts", ["WireSchema"]],
      ["web/src/protocol/function.ts", ["ProtocolFunctionSchema"]],
      ["web/src/protocol/wire.ts", ["WireSchema"]],
    ],
  );

  assert.deepEqual(schemaOwnershipViolations(analysis, {}), [
    "web/src/features/alias.ts: AliasSchema",
    "web/src/features/class.ts: ClassSchema",
    "web/src/features/clause.ts: ClauseSchema",
    "web/src/features/const.ts: ConstSchema",
    "web/src/features/default-anonymous.ts: default",
    "web/src/features/default-function.ts: DefaultFunctionSchema",
    "web/src/features/default.ts: DefaultSchema",
    "web/src/features/function.ts: FunctionSchema",
    "web/src/features/let.ts: LetSchema",
    "web/src/features/local-alias.ts: LocalAliasSchema",
    "web/src/features/reexport-alias.ts: ReexportedSchema",
    "web/src/features/reexport.ts: WireSchema",
  ]);
});

test("schema baselines recognize runtime export forms and mark type or forwarded remnants stale", () => {
  const analysis = syntheticSources({
    "protocol/wire.ts": "export const WireSchema = z.object({});",
    "schedules/function.ts": "export function FunctionSchema() {}",
    "schedules/class.ts": "export class ClassSchema {}",
    "schedules/clause.ts": "const ClauseSchema = z.object({});\nexport { ClauseSchema };",
    "schedules/alias.ts": "const BaseSchema = z.object({});\nexport { BaseSchema as AliasSchema };",
    "schedules/default.ts": "const DefaultSchema = z.object({});\nexport default DefaultSchema;",
    "schedules/reexport.ts": 'export { WireSchema } from "@/protocol/wire";',
    "schedules/became-type.ts":
      "type TypeSchema = z.infer<typeof WireSchema>;\nexport { TypeSchema };",
    "schedules/became-forwarded.ts":
      'import { WireSchema } from "@/protocol/wire";\nexport { WireSchema };',
  });

  const legacy = {
    "web/src/schedules/function.ts": ["FunctionSchema"],
    "web/src/schedules/class.ts": ["ClassSchema"],
    "web/src/schedules/clause.ts": ["ClauseSchema"],
    "web/src/schedules/alias.ts": ["AliasSchema"],
    "web/src/schedules/default.ts": ["DefaultSchema"],
    "web/src/schedules/reexport.ts": ["WireSchema"],
    "web/src/schedules/became-type.ts": ["TypeSchema"],
    "web/src/schedules/became-forwarded.ts": ["WireSchema"],
  };

  assert.deepEqual(schemaOwnershipViolations(analysis, legacy), []);
  assert.deepEqual(staleSchemaBaselineEntries(analysis, legacy), [
    "web/src/schedules/became-forwarded.ts: WireSchema",
    "web/src/schedules/became-type.ts: TypeSchema",
  ]);
});

test("count and membership baselines reject regressions and stale entries", () => {
  assert.deepEqual(baselineCountViolations({ a: 2, b: 1 }, { a: 1, b: 2, c: 1 }), {
    regressions: ["a: 2 exceeds baseline 1"],
    stale: ["b: baseline 2 is stale (actual 1)", "c: baseline 1 is stale (actual 0)"],
  });
  assert.deepEqual(setBaselineViolations(["a", "c"], ["a", "b"]), {
    violations: ["c"],
    stale: ["b"],
  });
});

test("directory SCC count follows relative .js imports", () => {
  const analysis = syntheticSources({
    "alpha/a.ts": 'import { b } from "../beta/b.js";',
    "beta/b.ts": 'import { a } from "../alpha/a";',
    "gamma/g.ts": 'import { a } from "@/alpha/a";',
    "delta/d.mjs": "export const d = 1;",
  });

  assert.equal(cyclicDirectoryCount(analysis), 2);
});
