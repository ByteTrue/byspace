import { describe, expect, test } from "vitest";
import {
  DEFAULT_DIRECT_CONNECTION_PORT,
  canSwitchToForm,
  editForm,
  editHost,
  editPromptPassword,
  editUri,
  openDirectConnection,
  parseDirectConnectionInput,
  promptForPassword,
  resolveConnection,
  resolveDirectConnectionResult,
  switchMode,
} from "./direct-connection";

describe("Direct connection input", () => {
  test("Connect reads whichever mode is visible", () => {
    let state = openDirectConnection();
    state = editForm(state, {
      host: "100.64.0.12",
      port: "7777",
      useTls: true,
      password: "alpha",
    });
    expect(resolveConnection(state)).toEqual({
      kind: "tcp",
      endpoint: "100.64.0.12:7777",
      useTls: true,
      password: "alpha",
    });

    state = switchMode(state, "uri");
    expect(state).toEqual({
      type: "uri",
      uri: "tcp://100.64.0.12:7777?ssl=true&password=alpha",
      passwordPrompt: null,
    });

    state = editUri(state, "tcp://192.168.1.20:6777?password=beta");
    expect(resolveConnection(state)).toEqual({
      kind: "tcp",
      endpoint: "192.168.1.20:6777",
      useTls: false,
      password: "beta",
    });

    state = switchMode(state, "form");
    expect(state).toEqual({
      type: "form",
      host: "192.168.1.20",
      port: "6777",
      useTls: false,
      password: "beta",
    });
  });

  test("a URI entered in Form mode connects from URI mode without requiring Host again", () => {
    let state = openDirectConnection();
    state = editForm(state, { host: "", port: DEFAULT_DIRECT_CONNECTION_PORT });
    state = switchMode(state, "uri");
    state = editUri(state, "tcp://100.64.0.12:6777?ssl=true");

    expect(resolveConnection(state)).toEqual({
      kind: "tcp",
      endpoint: "100.64.0.12:6777",
      useTls: true,
      password: undefined,
    });
  });

  test("typing a tcp:// URI into Host switches to URI mode and converts back to Form with its password and SSL", () => {
    const state = editHost(openDirectConnection(), "tcp://100.64.0.12:7777?ssl=true&password=pw");

    expect(state).toEqual({
      type: "uri",
      uri: "tcp://100.64.0.12:7777?ssl=true&password=pw",
      passwordPrompt: null,
    });
    expect(switchMode(state, "form")).toEqual({
      type: "form",
      host: "100.64.0.12",
      port: "7777",
      useTls: true,
      password: "pw",
    });
    expect(resolveConnection(state)).toEqual({
      kind: "tcp",
      endpoint: "100.64.0.12:7777",
      useTls: true,
      password: "pw",
    });
  });

  test("typing host:port into Host splits the port and stays in Form mode", () => {
    const state = editHost(openDirectConnection(), "100.64.0.12:7777");

    expect(state).toEqual({
      type: "form",
      host: "100.64.0.12",
      port: "7777",
      useTls: false,
      password: "",
    });
  });

  test("switching modes never fails on incomplete or invalid input", () => {
    let state = openDirectConnection();
    expect(switchMode(state, "uri")).toEqual({
      type: "uri",
      uri: "",
      passwordPrompt: null,
    });

    state = editForm(openDirectConnection(), {
      host: "100.64.0.12",
      port: "abc",
      useTls: true,
      password: "pw",
    });
    expect(resolveDirectConnectionResult(state)).toEqual({
      ok: false,
      error: "invalid_port",
    });
  });

  test("a pairing link switches to URI mode and keeps Form disabled", () => {
    const relayUrl = "relay://app.byspace.cc.cd:443/srv_test?key=abc";
    const state = editHost(openDirectConnection(), relayUrl);

    expect(state).toEqual({
      type: "uri",
      uri: relayUrl,
      passwordPrompt: null,
    });
    expect(canSwitchToForm(state)).toBe(false);
    expect(switchMode(state, "form")).toBe(state);
    expect(resolveConnection(state)).toEqual({
      kind: "relay",
      serverId: "srv_test",
      relayEndpoint: "app.byspace.cc.cd:443",
      useTls: false,
      daemonPublicKeyB64: "abc",
    });
  });

  test("URI mode prompts for a password after auth rejection and clears the prompt when the URI changes", () => {
    let state = switchMode(openDirectConnection(), "uri");
    state = editUri(state, "tcp://100.64.0.12:6777");
    state = promptForPassword(state, "password_required");

    expect(state).toEqual({
      type: "uri",
      uri: "tcp://100.64.0.12:6777",
      passwordPrompt: {
        host: "100.64.0.12:6777",
        reason: "password_required",
        password: "",
      },
    });

    state = editPromptPassword(state, "retry-secret");
    expect(resolveConnection(state)).toEqual({
      kind: "tcp",
      endpoint: "100.64.0.12:6777",
      useTls: false,
      password: "retry-secret",
    });

    state = promptForPassword(state, "incorrect_password");
    expect(state.type === "uri" && state.passwordPrompt).toEqual({
      host: "100.64.0.12:6777",
      reason: "incorrect_password",
      password: "retry-secret",
    });

    state = editUri(state, "tcp://100.64.0.12:6777?password=uri-secret");
    expect(state.type === "uri" && state.passwordPrompt).toBeNull();
    expect(resolveConnection(state)).toEqual({
      kind: "tcp",
      endpoint: "100.64.0.12:6777",
      useTls: false,
      password: "uri-secret",
    });

    state = promptForPassword(state, "incorrect_password");
    state = editPromptPassword(state, "another-stale-secret");
    state = editUri(state, "tcp://100.64.0.99:6777");
    expect(state.type === "uri" && state.passwordPrompt).toBeNull();
  });

  test("parseDirectConnectionInput keeps the relay endpoint label from a pairing URI", () => {
    expect(
      parseDirectConnectionInput(
        "relay://relay.example.com:443/srv_test?key=abc&ssl=true&label=Home%20VPS",
      ),
    ).toMatchObject({
      kind: "relay",
      serverId: "srv_test",
      relayEndpoint: "relay.example.com:443",
      label: "Home VPS",
    });
  });

  test("parseDirectConnectionInput parses raw connection URIs", () => {
    expect(parseDirectConnectionInput("tcp://192.168.1.40:6777?ssl=true&password=alpha")).toEqual({
      kind: "tcp",
      endpoint: "192.168.1.40:6777",
      useTls: true,
      password: "alpha",
    });
  });
});
