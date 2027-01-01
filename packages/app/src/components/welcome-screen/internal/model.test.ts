import { execFileSync, spawnSync } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { describe, expect, it } from "vitest";
import {
  connectButtonRows,
  DOWNLOAD_URL,
  INSTALL_METHODS,
  installSteps,
  type InstallMethod,
} from "./model";

function copiedText(method: InstallMethod, context = { canScan: false, onPhone: false }) {
  return installSteps(method, context).flatMap(({ detail }) =>
    detail?.kind === "copy" ? [detail.copies ?? detail.text] : [],
  );
}

/** Runs a command in an empty folder, with a `docker` that prints the arguments it was given. */
function runWithFakeDocker(command: string) {
  const cwd = mkdtempSync(path.join(tmpdir(), "paseo-install-command-"));
  try {
    const script = `docker() { printf '%s\\n' "$@"; }\n${command}`;
    // Git for Windows exposes git.exe in cmd/ without adding bin/sh.exe to PATH.
    let shell = "sh";
    if (process.platform === "win32") {
      const git = execFileSync("where.exe", ["git.exe"], { encoding: "utf8" }).split(/\r?\n/)[0];
      shell = path.resolve(path.dirname(git), "../bin/sh.exe");
    }
    const { status, stdout, error } = spawnSync(shell, ["-c", script], { cwd, encoding: "utf8" });
    if (error) throw error;
    return { status, args: stdout.split("\n").filter(Boolean) };
  } finally {
    rmSync(cwd, { recursive: true, force: true });
  }
}

describe("connect buttons", () => {
  it("puts the scanner first and the other methods behind Connect manually", () => {
    expect(connectButtonRows({ scan: true, ssh: false })).toEqual([
      [{ action: "scan", variant: "default" }],
      [{ action: "manual", variant: "ghost" }],
    ]);
  });

  it("offers the pairing link beside a direct connection without a scanner", () => {
    expect(connectButtonRows({ scan: false, ssh: false })).toEqual([
      [
        { action: "link", variant: "default" },
        { action: "direct", variant: "secondary" },
      ],
    ]);
  });

  it("adds Remote SSH under the pairing link in the desktop app", () => {
    expect(connectButtonRows({ scan: false, ssh: true })).toEqual([
      [{ action: "link", variant: "default" }],
      [
        { action: "direct", variant: "secondary" },
        { action: "ssh", variant: "secondary" },
      ],
    ]);
  });
});

describe("install steps", () => {
  it("shows a private same-origin invite command for a local browser", () => {
    for (const [hostname, link] of [
      ["localhost", "links.local"],
      ["127.0.0.1", "links.localIPv4"],
    ]) {
      const steps = installSteps("npm", { canScan: false, onPhone: false, hostname });
      expect(steps.map((step) => step.textKey)).toEqual([
        "onboarding.install.npm.localInvite",
        "onboarding.install.npm.pasteLocalInvite",
      ]);
      expect(steps[0].detail).toEqual({
        kind: "copy",
        text: "byspace access invite --add-device owner --expires 10m",
      });
      expect(steps[1].linkField).toBe(link);
    }
  });

  it("keeps local owner instructions out of remote and phone setup", () => {
    for (const context of [
      { hostname: "localhost.example.org", onPhone: false },
      { hostname: "localhost", onPhone: true },
    ]) {
      expect(
        installSteps("npm", { ...context, canScan: false }).some((step) => step.linkField),
      ).toBe(false);
    }
  });
  it("ends the CLI guide in the thing this app can pair with", () => {
    const last = (canScan: boolean, onPhone: boolean) =>
      installSteps("npm", { canScan, onPhone }).at(-1)?.textKey;
    expect(last(true, true)).toBe("onboarding.install.npm.getQrCode");
    expect(last(false, true)).toBe("onboarding.install.npm.getPairingLink");
    expect(last(false, false)).toBe("onboarding.install.npm.getPairingLink");
  });

  it("copies only the BySpace daemon startup command", () => {
    expect(copiedText("npm")).toEqual(["byspace daemon start"]);
  });

  it("uses the local Docker image with private storage and only a loopback port", () => {
    const [docker] = copiedText("docker");
    const { status, args } = runWithFakeDocker(docker);
    expect(status).toBe(0);
    expect(args).toContain("--pull=never");
    expect(args).toContain("127.0.0.1:6867:6867");
    expect(args).toContain("byspace-home:/home/byspace");
    expect(args.filter((arg) => arg.includes(":"))).toEqual([
      "127.0.0.1:6867:6867",
      "byspace-home:/home/byspace",
      "byspace:local",
    ]);
    expect(args.join(" ")).not.toContain("PASSWORD");
    expect(args.at(-1)).toBe("byspace:local");
  });

  it("downloads on a computer and gives a phone the address to open elsewhere", () => {
    const install = (canScan: boolean, onPhone: boolean) =>
      installSteps("desktop", { canScan, onPhone })[0].detail;
    const address = {
      kind: "copy",
      text: "github.com/ByteTrue/byspace/releases",
      copies: DOWNLOAD_URL,
    };
    expect(install(false, false)).toEqual({ kind: "download" });
    expect(install(true, true)).toEqual(address);
    expect(install(false, true)).toEqual(address);
  });

  it("changes only the pairing and download steps between apps", () => {
    for (const method of INSTALL_METHODS) {
      const web = installSteps(method, { canScan: false, onPhone: false });
      const phone = installSteps(method, { canScan: true, onPhone: true });
      expect(phone).toHaveLength(web.length);
    }
  });
});
