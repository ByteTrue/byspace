import { describe, expect, test } from "vitest";
import {
  HELLO_REJECTED_ACTION_LABEL_MAX,
  HelloRejectedActionSchema,
  parseHelloRejectedAction,
} from "./hello-rejected-action";
import { WSHelloRejectedMessageSchema } from "./messages";

describe("parseHelloRejectedAction", () => {
  test("accepts http and https destinations and normalizes them", () => {
    expect(
      parseHelloRejectedAction({ type: "open_url", url: " https://Example.com/login " }),
    ).toEqual({
      type: "open_url",
      url: "https://example.com/login",
    });
    expect(
      parseHelloRejectedAction({
        type: "open_url",
        url: "http://idp.example.com/path?next=1",
        label: "  Open SSO  ",
      }),
    ).toEqual({
      type: "open_url",
      url: "http://idp.example.com/path?next=1",
      label: "Open SSO",
    });
  });

  test("drops blank labels and truncates long labels", () => {
    expect(
      parseHelloRejectedAction({ type: "open_url", url: "https://example.com", label: "   " }),
    ).toEqual({ type: "open_url", url: "https://example.com/" });
    const longLabel = "x".repeat(HELLO_REJECTED_ACTION_LABEL_MAX + 20);
    expect(
      parseHelloRejectedAction({ type: "open_url", url: "https://example.com", label: longLabel }),
    ).toEqual({
      type: "open_url",
      url: "https://example.com/",
      label: "x".repeat(HELLO_REJECTED_ACTION_LABEL_MAX),
    });
  });

  test.each([
    "javascript:alert(1)",
    "data:text/html,hi",
    "file:///etc/passwd",
    "ftp://example.com/file",
    "mailto:owner@example.com",
    "not a url",
    "",
    `https://example.com/${"a".repeat(2048)}`,
  ])("rejects unsafe or malformed destination %s", (url) => {
    expect(parseHelloRejectedAction({ type: "open_url", url })).toBeUndefined();
  });

  test("rejects non-objects and unsupported action shapes", () => {
    for (const raw of [
      null,
      undefined,
      "open_url",
      42,
      [],
      { type: "retry" },
      { url: "https://example.com" },
      { type: "open_url", url: 42 },
    ]) {
      expect(parseHelloRejectedAction(raw)).toBeUndefined();
    }
  });

  test("the wire schema is structural and the message schema accepts a valid action", () => {
    expect(
      HelloRejectedActionSchema.safeParse({ type: "open_url", url: "https://example.com" }).success,
    ).toBe(true);
    expect(HelloRejectedActionSchema.safeParse({ type: "open_url", url: "" }).success).toBe(false);
    expect(
      WSHelloRejectedMessageSchema.parse({
        type: "hello.rejected",
        reason: "sso_required",
        accepts: [],
        action: { type: "open_url", url: "https://example.com", label: "Sign in" },
      }),
    ).toEqual({
      type: "hello.rejected",
      reason: "sso_required",
      accepts: [],
      action: { type: "open_url", url: "https://example.com", label: "Sign in" },
    });
  });
});
