import assert from "node:assert/strict";
import { after, test } from "node:test";
import { mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path, { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

import { sanitizeEnv } from "./audit-runner.mjs";
import { SERVER_IMPORT_PATH, runGoTestsUnchecked, summarizeGoTest } from "./audit.mjs";

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const GO_DIRECTIVE =
  readFileSync(join(REPO_ROOT, "go.mod"), "utf8").match(/^go\s+(\S+)/m)?.[1] ?? "1.23";
const FIXTURE_ROOT = mkdtempSync(join(tmpdir(), "byspace-audit-execution-"));
const GO_HOME = join(FIXTURE_ROOT, "home");
const GO_TMP = join(FIXTURE_ROOT, "tmp");
const GO_CACHE = join(FIXTURE_ROOT, "gocache");
const GO_MOD_CACHE = join(FIXTURE_ROOT, "gomodcache");
const GO_PATH = join(FIXTURE_ROOT, "gopath");
for (const dir of [GO_HOME, GO_TMP, GO_CACHE, GO_MOD_CACHE, GO_PATH]) {
  mkdirSync(dir, { recursive: true });
}

function safeParentEnv() {
  const env = {};
  for (const key of [
    "PATH",
    "PATHEXT",
    "SystemRoot",
    "SystemDrive",
    "ComSpec",
    "WINDIR",
    "GOROOT",
    "LD_LIBRARY_PATH",
    "DYLD_LIBRARY_PATH",
    "PROCESSOR_ARCHITECTURE",
    "NUMBER_OF_PROCESSORS",
    "OS",
  ]) {
    if (process.env[key] !== undefined) env[key] = process.env[key];
  }
  return env;
}

const GO_ENV = {
  ...safeParentEnv(),
  HOME: GO_HOME,
  USERPROFILE: GO_HOME,
  APPDATA: GO_HOME,
  LOCALAPPDATA: GO_HOME,
  TEMP: GO_TMP,
  TMP: GO_TMP,
  TMPDIR: GO_TMP,
  GOCACHE: GO_CACHE,
  GOMODCACHE: GO_MOD_CACHE,
  GOPATH: GO_PATH,
  GOENV: "off",
  GOTOOLCHAIN: "local",
  GOPROXY: "off",
  GOSUMDB: "off",
  CGO_ENABLED: "0",
  GOWORK: "off",
  FORCE_COLOR: "0",
};

after(() => {
  rmSync(FIXTURE_ROOT, { recursive: true, force: true, maxRetries: 20, retryDelay: 100 });
});

function createFixture(name, files) {
  const root = join(FIXTURE_ROOT, name);
  mkdirSync(root, { recursive: true });
  writeFileSync(join(root, "go.mod"), `module github.com/ByteTrue/byspace\n\ngo ${GO_DIRECTIVE}\n`);
  for (const [relative, content] of Object.entries(files)) {
    const file = join(root, relative);
    mkdirSync(dirname(file), { recursive: true });
    writeFileSync(file, content);
  }
  return root;
}

function onceTestSource(packageName, testNames) {
  return `package ${packageName}

import (
	"os"
	"path/filepath"
	"testing"
)

func recordRun(t *testing.T) {
	t.Helper()
	dir := os.Getenv("AUDIT_FIXTURE_RUNS")
	if dir == "" {
		t.Fatal("AUDIT_FIXTURE_RUNS is not set")
	}
	file, err := os.OpenFile(filepath.Join(dir, t.Name()), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("test ran more than once: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

${testNames.map((name) => `func ${name}(t *testing.T) {\n\trecordRun(t)\n}`).join("\n\n")}
`;
}

function runsDir(name) {
  const dir = join(FIXTURE_ROOT, name);
  mkdirSync(dir, { recursive: true });
  return dir;
}

test("real Go fixture executes every server shard and non-server package once", async () => {
  const runs = runsDir("runs-once");
  const root = createFixture("once", {
    "internal/server/server_test.go": onceTestSource("server", [
      "TestAlphaOnce",
      "TestBetaOnce",
      "TestGammaOnce",
    ]),
    "internal/helper/helper_test.go": onceTestSource("helper", ["TestHelperOnce"]),
    "internal/other/other_test.go": onceTestSource("other", ["TestOtherOnce"]),
  });
  const result = await runGoTestsUnchecked({
    root,
    goTargets: ["./..."],
    serverShards: 2,
    concurrency: 3,
    env: { ...GO_ENV, AUDIT_FIXTURE_RUNS: runs },
    timeoutMs: 120_000,
  });
  assert.equal(result.ok, true, result.out);
  assert.deepEqual(readdirSync(runs).sort(), [
    "TestAlphaOnce",
    "TestBetaOnce",
    "TestGammaOnce",
    "TestHelperOnce",
    "TestOtherOnce",
  ]);
  assert.ok(result.out.includes(`[audit] 任务：${SERVER_IMPORT_PATH} [shard 1/2]`), result.out);
  assert.ok(result.out.includes(`[audit] 任务：${SERVER_IMPORT_PATH} [shard 2/2]`), result.out);
  assert.ok(
    result.out.includes("[audit] 任务：github.com/ByteTrue/byspace/internal/helper"),
    result.out,
  );
  assert.ok(
    result.out.includes("[audit] 任务：github.com/ByteTrue/byspace/internal/other"),
    result.out,
  );
  assert.equal(summarizeGoTest(result.out, result.ok, false), "顶层测试：通过 5，跳过 0");
});

test("real Go fixture reports ordinary failures with package and shard without verbose output", async () => {
  const root = createFixture("failure", {
    "internal/server/server_test.go": `package server

import "testing"

func TestAOrdinaryFailure(t *testing.T) {
	t.Fatal("fixture ordinary failure")
}

func TestBOther(t *testing.T) {}
`,
  });
  const result = await runGoTestsUnchecked({
    root,
    goTargets: ["./..."],
    serverShards: 2,
    concurrency: 2,
    env: GO_ENV,
    timeoutMs: 120_000,
  });
  assert.equal(result.ok, false, result.out);
  const summary = summarizeGoTest(result.out, result.ok, false);
  assert.match(summary, /失败 1 个:/);
  assert.ok(summary.includes(`${SERVER_IMPORT_PATH} [shard 1/2]`), summary);
  assert.match(summary, /TestAOrdinaryFailure/);
  assert.doesNotMatch(summary, /详见 --verbose/);
});

test("real Go fixture reports goroutine panics with package and shard without verbose output", async () => {
  const root = createFixture("panic", {
    "internal/server/server_test.go": `package server

import "testing"

func TestAGoroutinePanic(t *testing.T) {
	done := make(chan struct{})
	go func() {
		panic("fixture goroutine panic")
	}()
	<-done
}

func TestBOther(t *testing.T) {}
`,
  });
  const result = await runGoTestsUnchecked({
    root,
    goTargets: ["./..."],
    serverShards: 2,
    concurrency: 2,
    env: GO_ENV,
    timeoutMs: 120_000,
  });
  assert.equal(result.ok, false, result.out);
  const summary = summarizeGoTest(result.out, result.ok, false);
  assert.ok(summary.includes(`${SERVER_IMPORT_PATH} [shard 1/2]`), summary);
  assert.match(summary, /panic/i);
  assert.doesNotMatch(summary, /详见 --verbose/);
});

test("an empty Go package selection is not a successful audit", async () => {
  const root = createFixture("no-tests", { "internal/plain/plain.go": "package plain\n" });
  const result = await runGoTestsUnchecked({ root, goTargets: ["./internal/plain"], env: GO_ENV });
  assert.equal(result.ok, false, result.out);
  assert.notEqual(result.status, 0);
  assert.match(summarizeGoTest(result.out, result.ok), /没有可执行的测试包：\.\/internal\/plain/);
});

test("real Go fixture fails when a compiled test binary matches no tests", async () => {
  const root = createFixture("no-match", {
    "internal/notests/notests_test.go": `package notests

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	os.Exit(m.Run())
}
`,
  });
  const result = await runGoTestsUnchecked({
    root,
    goTargets: ["./..."],
    serverShards: 2,
    concurrency: 2,
    env: GO_ENV,
    timeoutMs: 120_000,
  });
  assert.equal(result.ok, false, result.out);
  assert.notEqual(result.status, 0);
  assert.match(result.out, /testing: warning: no tests to run/);
  assert.ok(result.out.includes("github.com/ByteTrue/byspace/internal/notests"), result.out);
  const summary = summarizeGoTest(result.out, result.ok, false);
  assert.ok(summary.includes("github.com/ByteTrue/byspace/internal/notests"), summary);
  assert.match(summary, /没有运行任何测试/);
});

test("real Go fixture keeps intentional platform skips passing and honors explicit env opt-in", async () => {
  const runs = runsDir("runs-skip");
  const root = createFixture("skip", {
    "internal/server/server_test.go": `package server

import (
	"os"
	"path/filepath"
	"testing"
)

func recordRun(t *testing.T) {
	t.Helper()
	dir := os.Getenv("AUDIT_FIXTURE_RUNS")
	if dir == "" {
		t.Fatal("AUDIT_FIXTURE_RUNS is not set")
	}
	file, err := os.OpenFile(filepath.Join(dir, t.Name()), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("test ran more than once: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAPlatformSkip(t *testing.T) {
	recordRun(t)
	t.Skip("intentional platform skip")
}

func TestBExplicitProviderOptIn(t *testing.T) {
	recordRun(t)
	if os.Getenv("ANTHROPIC_API_KEY") != "" || os.Getenv("CLAUDE_CONFIG_DIR") != "" || os.Getenv("CODEX_HOME") != "" || os.Getenv("OPENAI_API_KEY") != "" {
		t.Fatal("ambient provider environment leaked into audit child")
	}
	want := "fixture" + "-" + "opt-in"
	t.Setenv("ANTHROPIC_API_KEY", want)
	if os.Getenv("ANTHROPIC_API_KEY") != want {
		t.Fatal("explicit fixture opt-in did not take effect")
	}
}
`,
  });
  const env = sanitizeEnv(
    {
      ...GO_ENV,
      AUDIT_FIXTURE_RUNS: runs,
      ANTHROPIC_API_KEY: "ambient-fixture-key",
      CLAUDE_CONFIG_DIR: "/fixture/claude",
      CODEX_HOME: "/fixture/codex",
      OPENAI_API_KEY: "ambient-openai-key",
    },
    { FORCE_COLOR: "0" },
  );
  const result = await runGoTestsUnchecked({
    root,
    goTargets: ["./..."],
    serverShards: 2,
    concurrency: 2,
    verbose: false,
    env,
    timeoutMs: 120_000,
  });
  assert.equal(result.ok, true, result.out);
  assert.deepEqual(readdirSync(runs).sort(), ["TestAPlatformSkip", "TestBExplicitProviderOptIn"]);
  assert.match(result.out, /--- SKIP: TestAPlatformSkip/);
  assert.equal(summarizeGoTest(result.out, result.ok, false), "顶层测试：通过 1，跳过 1");
});
