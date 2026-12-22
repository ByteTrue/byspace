import {
  accessSync,
  constants,
  mkdtempSync,
  mkdirSync,
  readFileSync,
  rmSync,
  statSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { z } from "zod";
import type { WorkerDaemonConfig } from "./worker-provider-config";

export const syntheticCodexKey = "fixture-only-not-a-credential";
export const codexIdentityModels = [
  { id: "fixture/model-one", label: "Fixture One", isDefault: true },
  { id: "fixture/model-two", label: "Fixture Two" },
];

export interface CodexIdentityPeer {
  id: string;
  label: string;
  capture: string;
  home: string;
  keyed: boolean;
}

export interface CodexIdentityFixture {
  config: WorkerDaemonConfig;
  environment: Record<string, string>;
  peers: CodexIdentityPeer[];
  close(): void;
}

const requestSchema = z
  .object({
    method: z.string(),
    params: z.record(z.string(), z.unknown()),
  })
  .passthrough();

export function readCodexIdentityRequests(capture: string) {
  return readFileSync(capture, "utf8")
    .trim()
    .split("\n")
    .filter(Boolean)
    .map((line) => requestSchema.parse(JSON.parse(line)));
}

export function validateCodexIdentityCommand(command: string[]): void {
  if (command.length !== 4 || command.some((arg) => !arg.trim() || arg.includes("\0"))) {
    throw new Error("Codex identity fixture needs four nonblank argv entries");
  }
  for (const file of command.slice(0, 3)) {
    if (!path.isAbsolute(file) || !statSync(file).isFile()) {
      throw new Error(
        "Codex identity fixture executable, script and scenario must be absolute files",
      );
    }
  }
  accessSync(
    command[0],
    process.platform === "win32" ? constants.R_OK : constants.R_OK | constants.X_OK,
  );
  accessSync(command[1], constants.R_OK);
  if (command[3] !== "codex-identity-fixture")
    throw new Error("Invalid Codex identity fixture marker");
}

export function createCodexIdentityFixture(): CodexIdentityFixture {
  const root = mkdtempSync(path.join(tmpdir(), "byspace-codex-identity-"));
  try {
    const script = path.resolve(
      import.meta.dirname,
      "../../../../internal/testutil/codexfixture/peer.mjs",
    );
    const peers: CodexIdentityPeer[] = [
      {
        id: "local-codex",
        label: "Keyless Codex",
        capture: path.join(root, "local.jsonl"),
        home: path.join(root, "local"),
        keyed: false,
      },
      {
        id: "keyed-codex",
        label: "Keyed Codex",
        capture: path.join(root, "keyed.jsonl"),
        home: path.join(root, "keyed"),
        keyed: true,
      },
    ];
    const rows = peers.map((peer) => ({
      id: `${peer.id}-history`,
      modelProvider: `byspace:${peer.id}`,
      preview: `${peer.label} history`,
      updatedAt: 1900000000,
    }));
    const providers: Record<string, Record<string, unknown>> = {
      claude: { enabled: false },
      codex: { enabled: false },
      opencode: { enabled: false },
      pi: { enabled: false },
      mock: { enabled: false },
    };
    const peerCommands = new Map<string, string[]>();
    for (const peer of peers) {
      mkdirSync(peer.home);
      const scenario = path.join(peer.home, "scenario.json");
      writeFileSync(
        scenario,
        JSON.stringify({
          capture: peer.capture,
          savedProvider: `byspace:${peer.id}`,
          rows,
          expectedEnvironment: {
            CODEX_HOME: peer.home,
            OPENAI_API_KEY: peer.keyed ? syntheticCodexKey : null,
          },
        }),
      );
      const command = [process.execPath, script, scenario, "codex-identity-fixture"];
      validateCodexIdentityCommand(command);
      peerCommands.set(peer.id, command);
    }
    for (const peer of peers) {
      const command = peerCommands.get(peer.id);
      if (!command) throw new Error("missing validated Codex identity fixture command");
      const env: Record<string, string> = {
        CODEX_HOME: peer.home,
        OPENAI_BASE_URL: "https://gateway.invalid/v1/responses/",
      };
      if (peer.keyed) env.OPENAI_API_KEY = syntheticCodexKey;
      providers[peer.id] = {
        extends: "codex",
        label: peer.label,
        command,
        env,
        unsetEnv: ["OPENAI_API_KEY", "OPENAI_BASE_URL"],
        models: codexIdentityModels,
      };
    }
    return {
      config: { version: 1, agents: { providers } },
      environment: {
        HOME: root,
        USERPROFILE: root,
        CODEX_HOME: root,
        OPENAI_API_KEY: "",
        OPENAI_BASE_URL: "",
        CODEX_COMMAND: "",
        LOCAL_CODEX_COMMAND: "",
        KEYED_CODEX_COMMAND: "",
      },
      peers,
      close() {
        rmSync(root, { recursive: true, force: true });
      },
    };
  } catch (error) {
    rmSync(root, { recursive: true, force: true });
    throw error;
  }
}
