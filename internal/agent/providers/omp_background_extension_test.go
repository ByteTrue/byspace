package providers

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil/idlenative"
)

func TestNativeJobsOMPExtensionLifetime(t *testing.T) {
	for _, protocol := range []string{"omp", "omp-fail"} {
		t.Run(protocol, func(t *testing.T) {
			exe, args, env, _ := idlenative.Launch(t, "omp")
			args[0] = "-test.run=^TestNativeJobsPeer$"
			idlenative.ValidateExecutable(t, exe, args)
			captured := filepath.Join(t.TempDir(), "argv.json")
			env = append(env, "BYSPACE_NATIVE_JOBS_PEER="+protocol, "BYSPACE_NATIVE_JOBS_ARGS="+captured)
			session, err := StartOMPSession(LaunchConfig{Provider: "omp", Cwd: t.TempDir(), Env: env, SystemPrompt: "append after native discovery"}, exe, args)
			if protocol == "omp-fail" && err == nil {
				session.Close()
				t.Fatal("failed process was accepted")
			}
			if protocol == "omp" && err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(captured)
			if err != nil {
				t.Fatal(err)
			}
			var argv []string
			if err := json.Unmarshal(raw, &argv); err != nil {
				t.Fatal(err)
			}
			extension := ""
			for i, arg := range argv {
				if strings.Contains(arg, "system-prompt") {
					t.Fatalf("native APPEND_SYSTEM discovery overridden: %v", argv)
				}
				if arg == "--extension" && i+1 < len(argv) {
					extension = argv[i+1]
				}
			}
			if !filepath.IsAbs(extension) {
				t.Fatalf("missing absolute extension: %v", argv)
			}
			if session != nil {
				if _, err := os.Stat(extension); err != nil {
					t.Fatal(err)
				}
				if err := session.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := os.Stat(extension); !os.IsNotExist(err) {
				t.Fatalf("extension survived lifetime: %v", err)
			}
		})
	}
}

func TestNativeJobsOMPExtensionHost(t *testing.T) {
	path, cleanup, err := writeOMPBackgroundExtension("Follow workspace instructions.")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	node, err = filepath.Abs(node)
	if err != nil {
		t.Fatal(err)
	}
	// This is a controlled extension host using the real generated module and real timers.
	source := `
import assert from "node:assert/strict";
import { pathToFileURL } from "node:url";
import { EventEmitter } from "node:events";
import { setTimeout as delay } from "node:timers/promises";
const { default: extension } = await import(pathToFileURL(process.argv[1]));
const host = new EventEmitter();
extension(host);
const apply = host.listeners("before_agent_start")[0];
assert.deepEqual(apply({systemPrompt:["APPEND_SYSTEM.md", "native"]}).systemPrompt,
 ["APPEND_SYSTEM.md", "native", "Follow workspace instructions."]);
assert.equal(apply({systemPrompt:"APPEND_SYSTEM.md"}).systemPrompt,
 "APPEND_SYSTEM.md\n\nFollow workspace instructions.");
let jobs = [{id:"job", type:"bash", label:"build", command:"controlled"},
 {id:"future", type:"new-kind", label:"unknown"}];
let broken = false;
const statuses = [];
const ctx = { getAsyncJobSnapshot() { if (broken) throw Error("bad snapshot"); return {running:jobs}; },
 ui: { setStatus(key, text) { assert.equal(key,"byspace:background-work"); statuses.push(JSON.parse(text)); } } };
host.emit("session_start", {}, ctx);
assert.equal(statuses.at(-1).jobs.length,2);
jobs = [];
await delay(300);
assert.deepEqual(statuses.at(-1),{v:1,jobs:[]});
broken = true;
await delay(300);
assert.deepEqual(statuses.at(-1),{v:1,jobs:null});
host.emit("session_shutdown");
const count = statuses.length;
await delay(300);
assert.equal(statuses.length,count);
// Older extension APIs cannot turn an unavailable snapshot into proof of no work.
host.emit("session_switch", {}, {ui:ctx.ui});
host.emit("session_shutdown");
`
	args := []string{"--input-type=module", "-e", source, path}
	idlenative.ValidateExecutable(t, node, args)
	idlenative.ValidateExecutable(t, path, nil)
	cmd := exec.CommandContext(t.Context(), node, args...)
	cmd.Env = []string{"SystemRoot=" + os.Getenv("SystemRoot")}
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("extension host: %v\n%s", err, output)
	}
	cleanup()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("extension survived cleanup: %v", err)
	}
}
