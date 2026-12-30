import { test } from "node:test";
import assert from "node:assert/strict";
import vm from "node:vm";
import { readFileSync } from "node:fs";

test("only explicitly marked visible test controls accept input; snapshots omit values", () => {
  const script = readFileSync(new URL("./guest.js", import.meta.url), "utf8");
  class Input {
    constructor() {
      this.dataset = { byspaceTest: "title" };
      this.type = "text";
      this.autocomplete = "off";
    }
    set value(text) {
      this.current = text;
    }
    checkVisibility() {
      return true;
    }
    getBoundingClientRect() {
      return { left: 4, top: 4, width: 100, height: 30 };
    }
    dispatchEvent() {}
    focus() {
      this.focused = true;
    }
  }
  const field = new Input();
  const env = {
    innerWidth: 400,
    innerHeight: 200,
    location: { href: "http://127.0.0.1:3412/test" },
    document: {
      documentElement: { dataset: {} },
      querySelector: () => null,
      querySelectorAll: () => [field],
      elementFromPoint: () => field,
    },
    Event,
    HTMLInputElement: Input,
  };
  const call = (cmd) => vm.runInNewContext(script, env)(cmd, env.location.href, "title", "demo");
  assert.equal(call("browser_snapshot"), null);
  env.document.documentElement.dataset.byspaceTest = "allow";
  assert.equal(call("browser_fill"), "filled");
  assert.equal(field.current, "demo");
  assert.equal(call("browser_snapshot"), "title text");
  field.type = "password";
  assert.equal(call("browser_fill"), null);
  field.type = "file";
  assert.match(call("browser_upload"), /select/);
  assert.equal(field.focused, true);
  env.document.querySelector = () => field;
  assert.equal(call("browser_screenshot"), null);
});
