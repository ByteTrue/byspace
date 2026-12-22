import { describe, expect, it } from "vitest";
import { chmodSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import {
  createCodexIdentityFixture,
  syntheticCodexKey,
  validateCodexIdentityCommand,
} from "./codex-identity-fixture";

describe("Codex identity worker fixtures", () => {
  it("validates absolute peer files and nonblank argv before worker configuration", () => {
    const fixture = createCodexIdentityFixture();
    try {
      const configured = fixture.config.agents?.providers;
      if (!configured) throw new Error("missing fixture providers");
      expect(Object.keys(configured).sort()).toEqual([
        "claude",
        "codex",
        "keyed-codex",
        "local-codex",
        "mock",
        "opencode",
        "pi",
      ]);
      for (const peer of fixture.peers) {
        const entry = configured[peer.id];
        const command = entry.command;
        if (
          !Array.isArray(command) ||
          !command.every((arg): arg is string => typeof arg === "string")
        )
          throw new Error("invalid fixture command");
        expect(() => validateCodexIdentityCommand(command)).not.toThrow();
        expect(entry.env).toEqual(
          peer.keyed
            ? {
                CODEX_HOME: peer.home,
                OPENAI_BASE_URL: "https://gateway.invalid/v1/responses/",
                OPENAI_API_KEY: syntheticCodexKey,
              }
            : { CODEX_HOME: peer.home, OPENAI_BASE_URL: "https://gateway.invalid/v1/responses/" },
        );
      }
    } finally {
      fixture.close();
    }
  });

  it("refuses guessed commands, missing files, and blank arguments", () => {
    const root = mkdtempSync(path.join(tmpdir(), "codex-command-"));
    const script = path.join(root, "peer.mjs");
    const scenario = path.join(root, "scenario.json");
    writeFileSync(script, "// controlled file\n");
    writeFileSync(scenario, "{}");
    try {
      expect(() =>
        validateCodexIdentityCommand(["node", script, scenario, "codex-identity-fixture"]),
      ).toThrow();
      expect(() =>
        validateCodexIdentityCommand([
          process.execPath,
          path.join(root, "absent"),
          scenario,
          "codex-identity-fixture",
        ]),
      ).toThrow();
      expect(() =>
        validateCodexIdentityCommand([process.execPath, script, scenario, " "]),
      ).toThrow();
      expect(() =>
        validateCodexIdentityCommand([
          process.execPath,
          script,
          scenario,
          "codex-identity-fixture",
          "",
        ]),
      ).toThrow();
      expect(() =>
        validateCodexIdentityCommand([
          process.execPath,
          script,
          scenario,
          "codex-identity-\0fixture",
        ]),
      ).toThrow();
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });

  it.skipIf(process.platform === "win32")(
    "refuses unreadable and non-executable peer files where permissions are enforced",
    () => {
      const root = mkdtempSync(path.join(tmpdir(), "codex-command-access-"));
      const executable = path.join(root, "peer-executable");
      const script = path.join(root, "peer.mjs");
      const scenario = path.join(root, "scenario.json");
      writeFileSync(executable, "// controlled executable\n");
      writeFileSync(script, "// controlled file\n");
      writeFileSync(scenario, "{}");
      const command = [executable, script, scenario, "codex-identity-fixture"];
      try {
        chmodSync(executable, 0o755);
        chmodSync(script, 0o644);
        expect(() => validateCodexIdentityCommand(command)).not.toThrow();

        chmodSync(executable, 0o644);
        expect(() => validateCodexIdentityCommand(command)).toThrow();

        chmodSync(executable, 0o755);
        chmodSync(script, 0o000);
        expect(() => validateCodexIdentityCommand(command)).toThrow();

        chmodSync(script, 0o644);
        chmodSync(executable, 0o111);
        expect(() => validateCodexIdentityCommand(command)).toThrow();
      } finally {
        rmSync(root, { recursive: true, force: true });
      }
    },
  );
});
