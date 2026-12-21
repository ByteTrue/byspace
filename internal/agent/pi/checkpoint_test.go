package pi

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestCheckpointRequestLifecycle(t *testing.T) {
	path, cleanup, err := WriteIntegrationExtension(ExtensionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	cmd := exec.Command("node", "--input-type=module", "--eval", `
import assert from "node:assert/strict";
import integration from "./byspace-integration.mjs";
const notifications = [];
const handlers = new Map();
const ctx = { ui: { notify: value => notifications.push(value) }, sessionManager: { getEntries: () => [] } };
integration({ on(name, fn) { handlers.set(name, [...(handlers.get(name) ?? []), fn]); }, registerCommand() {} });
async function emit(name, event = {}) {
  for (const fn of handlers.get(name) ?? []) {
    const result = await fn(event, ctx);
    if (result?.message) Object.assign(event.message, result.message);
    if (result?.messages) event.messages = result.messages;
  }
  return event;
}
const text = text => ({ type: "text", text });
const image = { type: "image", mimeType: "image/png", data: "AA==" };
const prompt = "continue\n\n<byspace-system>\n[BySpace archived Chief checkpoint context. Background only.]\nBYSPACE_CHECKPOINT_REQUEST_TOKEN:current\n\nCheckpoint 2: approved\n</byspace-system>";
const prepare = prompt => emit("before_agent_start", { messageType: "user", prompt });
const prior = [{ role: "system", content: "base", toolsAdded: [{name:"read"}] }, { role: "user", content: "earlier" }, { role: "assistant", content: [text("ok")] }];
const starts = () => notifications.filter(value => value.startsWith("BYSPACE_PROVIDER_TURN_STARTED "));
await prepare(prompt.replace(":current", ":aborted"));
await prepare(prompt);
await emit("agent_start");
const user = { role: "user", content: [text(prompt), image] };
await emit("message_end", { message: user });
const projected = async messages => (await emit("context_with_system", { messages: structuredClone(messages) })).messages;
const request = await projected([...prior, user]);
const failures = [];
function check(name, assertion) { try { assertion(); } catch (error) { failures.push(name + ": " + error.message); } }
check("preparation cannot acknowledge", () => assert.deepEqual(starts(), []));
check("resumed system prompt", () => assert.match(JSON.stringify(request[0]), /Checkpoint 2: approved/));
check("image and visible text", () => assert.deepEqual(request.at(-1).content, [text("continue"), image]));
check("native history", () => assert.deepEqual(user.content, [text("continue"), image]));
assert.deepEqual(request[0].toolsAdded, prior[0].toolsAdded);
assert.doesNotMatch(JSON.stringify(request), /BYSPACE_CHECKPOINT_REQUEST_TOKEN/);
await emit("after_provider_response", {status: 429});
check("rejected request", () => assert.deepEqual(starts(), []));
await emit("after_provider_response", {status: 200});
await emit("provider_stream_event", {data: {type:"content"}});
check("one confirmation", () => assert.deepEqual(starts(), ["BYSPACE_PROVIDER_TURN_STARTED current"]));
await emit("agent_settled");
await prepare("next");
const next = await projected([...prior, user, {role:"user", content:"next"}]);
assert.doesNotMatch(JSON.stringify(next), /Checkpoint 2|BYSPACE_CHECKPOINT_REQUEST_TOKEN/);
assert.deepEqual(failures, []);
`)
	cmd.Dir = filepath.Dir(path)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("checkpoint lifecycle: %v\n%s", err, output)
	}
}
