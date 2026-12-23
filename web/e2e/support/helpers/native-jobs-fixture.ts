import type { ChildProcess } from "node:child_process";
import { constants as fsConstants } from "node:fs";
import { access, readFile, rm, stat, writeFile } from "node:fs/promises";
import path from "node:path";
import { z } from "zod";

export const NATIVE_JOBS_READY_TIMEOUT_MS = 15_000;
export const NATIVE_JOBS_STOP_TIMEOUT_MS = 5_000;
export const NATIVE_JOBS_KILL_TIMEOUT_MS = 2_000;
export const NATIVE_JOBS_READY_POLL_MS = 50;

const MAX_CAPTURED_OUTPUT_CHARS = 64 * 1024;
const STREAM_DRAIN_TIMEOUT_MS = 100;

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

const fixtureIdSchema = z
  .string()
  .min(1)
  .refine((value) => value.trim().length > 0 && !value.includes("\0"), {
    message: "must be a non-blank id without NUL bytes",
  });

const fixtureUrlSchema = z
  .string()
  .url()
  .superRefine((value, ctx) => {
    let parsed: URL;
    try {
      parsed = new URL(value);
    } catch {
      ctx.addIssue({ code: "custom", message: "must be a valid URL" });
      return;
    }
    if (parsed.protocol !== "http:" || parsed.hostname !== "127.0.0.1") {
      ctx.addIssue({ code: "custom", message: "must be an http://127.0.0.1 URL" });
    }
    if (!parsed.port) {
      ctx.addIssue({ code: "custom", message: "must include an explicit loopback port" });
    }
    if (
      parsed.username ||
      parsed.password ||
      parsed.search ||
      parsed.hash ||
      parsed.pathname !== "/"
    ) {
      ctx.addIssue({ code: "custom", message: "must be a bare loopback origin" });
    }
  });

export const NativeJobsFixtureSchema = z.strictObject({
  url: fixtureUrlSchema,
  serverId: fixtureIdSchema,
  agentId: fixtureIdSchema,
  workspaceId: fixtureIdSchema,
});

export type NativeJobsFixture = z.infer<typeof NativeJobsFixtureSchema>;

export function parseNativeJobsFixture(raw: string): NativeJobsFixture {
  let value: unknown;
  try {
    value = JSON.parse(raw);
  } catch (error) {
    throw new Error(`Fixture ready file is not valid JSON: ${errorMessage(error)}`, {
      cause: error,
    });
  }
  const parsed = NativeJobsFixtureSchema.safeParse(value);
  if (!parsed.success) {
    const issues = parsed.error.issues
      .map((issue) => `${issue.path.join(".") || "(root)"}: ${issue.message}`)
      .join("; ");
    throw new Error(`Fixture ready file failed validation: ${issues}`);
  }
  return parsed.data;
}

export async function readNativeJobsFixture(readyFile: string): Promise<NativeJobsFixture> {
  return parseNativeJobsFixture(await readFile(readyFile, "utf8"));
}

/**
 * Windows files have no execute permission bit, so Node's X_OK is meaningless there.
 * Both platforms require the file to be readable; POSIX additionally requires the
 * fixture executable to be executable before we spawn it.
 */
export function requiredFixtureAccessMode(
  executable: boolean,
  platform: NodeJS.Platform = process.platform,
): number {
  if (!executable) return fsConstants.R_OK;
  if (platform === "win32") return fsConstants.R_OK;
  return fsConstants.R_OK | fsConstants.X_OK;
}

export interface FixtureFileOptions {
  executable?: boolean;
  platform?: NodeJS.Platform;
  env?: NodeJS.ProcessEnv;
}

export async function resolveFixtureFile(
  name: string,
  options: FixtureFileOptions = {},
): Promise<string> {
  const env = options.env ?? process.env;
  const value = env[name];
  if (!value || value.includes("\0") || !path.isAbsolute(value)) {
    throw new Error(`${name} must name an explicit absolute fixture file`);
  }

  let info;
  try {
    info = await stat(value);
  } catch (error) {
    throw new Error(`${name} must name an explicit absolute fixture file: ${value}`, {
      cause: error,
    });
  }
  if (!info.isFile()) {
    throw new Error(`${name} must name a regular fixture file: ${value}`);
  }

  const executable = options.executable === true;
  const mode = requiredFixtureAccessMode(executable, options.platform);
  try {
    await access(value, mode);
  } catch (error) {
    const requirement = executable ? "readable executable" : "readable";
    throw new Error(`${name} must be a ${requirement} file: ${value}`, { cause: error });
  }
  return value;
}

export function assertSafeArgv(argv: readonly string[]): void {
  if (argv.length === 0) {
    throw new Error("Fixture argv must not be empty");
  }
  for (const arg of argv) {
    if (typeof arg !== "string" || arg.trim().length === 0) {
      throw new Error("Fixture argv entries must be non-blank strings");
    }
    if (arg.includes("\0")) {
      throw new Error("Fixture argv entries must not contain NUL bytes");
    }
  }
}

export interface FixtureExitInfo {
  code: number | null;
  signal: NodeJS.Signals | null;
}

export interface OwnedFixtureProcessOptions {
  stopTimeoutMs?: number;
  killTimeoutMs?: number;
}

/**
 * Owns exactly one spawned fixture process. Cleanup only signals this ChildProcess
 * handle directly; it never kills by port, name, tree, or an external PID lookup.
 */
export class OwnedFixtureProcess {
  readonly child: ChildProcess;
  private readonly exitPromise: Promise<void>;
  private readonly closePromise: Promise<void>;
  private exitInfo: FixtureExitInfo | undefined;
  private spawnError: Error | undefined;
  private streamsClosed = false;
  private output = "";
  private truncatedOutput = false;
  private cleanupIssues: string[] = [];

  constructor(child: ChildProcess) {
    this.child = child;

    let resolveExit!: () => void;
    this.exitPromise = new Promise<void>((resolve) => {
      resolveExit = resolve;
    });
    let resolveClose!: () => void;
    this.closePromise = new Promise<void>((resolve) => {
      resolveClose = resolve;
    });

    child.once("exit", (code, signal) => {
      this.exitInfo = { code, signal };
      resolveExit();
    });
    child.once("close", () => {
      this.streamsClosed = true;
      resolveClose();
    });
    child.once("error", (error) => {
      this.spawnError = error;
      if (child.pid === undefined) {
        if (!this.exitInfo) this.exitInfo = { code: null, signal: null };
        if (!this.streamsClosed) {
          this.streamsClosed = true;
          resolveClose();
        }
        resolveExit();
      }
    });

    child.stdout?.on("data", (chunk: Buffer | string) => this.capture(chunk));
    child.stderr?.on("data", (chunk: Buffer | string) => this.capture(chunk));
  }

  private capture(chunk: Buffer | string): void {
    this.output += typeof chunk === "string" ? chunk : chunk.toString("utf8");
    if (this.output.length > MAX_CAPTURED_OUTPUT_CHARS) {
      this.output = this.output.slice(-MAX_CAPTURED_OUTPUT_CHARS);
      this.truncatedOutput = true;
    }
  }

  hasExited(): boolean {
    return (
      this.exitInfo !== undefined || this.child.exitCode !== null || this.child.signalCode !== null
    );
  }

  private currentExit(): FixtureExitInfo | undefined {
    if (this.exitInfo) return this.exitInfo;
    if (this.child.exitCode !== null || this.child.signalCode !== null) {
      return { code: this.child.exitCode, signal: this.child.signalCode };
    }
    return undefined;
  }

  async waitForExit(timeoutMs: number): Promise<boolean> {
    if (this.hasExited()) return true;
    if (timeoutMs <= 0) return this.hasExited();
    let timer: ReturnType<typeof setTimeout> | undefined;
    const timeout = new Promise<false>((resolve) => {
      timer = setTimeout(() => resolve(false), timeoutMs);
    });
    try {
      return await Promise.race([this.exitPromise.then(() => true), timeout]);
    } finally {
      if (timer) clearTimeout(timer);
    }
  }

  async waitForStreamsClosed(timeoutMs = STREAM_DRAIN_TIMEOUT_MS): Promise<void> {
    if (this.streamsClosed) return;
    if (timeoutMs <= 0) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const timeout = new Promise<void>((resolve) => {
      timer = setTimeout(resolve, timeoutMs);
    });
    try {
      await Promise.race([this.closePromise, timeout]);
    } finally {
      if (timer) clearTimeout(timer);
    }
  }

  outputText(): string {
    return this.output;
  }

  diagnostic(): string {
    const exit = this.currentExit();
    const state = exit
      ? `exit code ${exit.code ?? "null"}, signal ${exit.signal ?? "null"}`
      : `pid ${this.child.pid ?? "unknown"} still running`;
    const lines = [`Fixture process ${state}.`];
    if (this.spawnError) lines.push(`Spawn error: ${this.spawnError.message}`);
    for (const issue of this.cleanupIssues) lines.push(`Cleanup issue: ${issue}`);
    const output = this.output.trim();
    if (output) {
      lines.push(
        `${this.truncatedOutput ? "Captured output (tail, truncated)" : "Captured output"}:`,
        output,
      );
    } else {
      lines.push("Captured output: (none)");
    }
    return lines.join("\n");
  }

  async diagnosticAfterDrain(): Promise<string> {
    if (this.hasExited()) await this.waitForStreamsClosed();
    return this.diagnostic();
  }

  private signalOwnedChild(signal: NodeJS.Signals): void {
    if (this.hasExited()) return;
    try {
      this.child.kill(signal);
    } catch (error) {
      this.cleanupIssues.push(`direct ${signal} failed: ${errorMessage(error)}`);
    }
  }

  async stopAndTerminate(
    stopFile: string | undefined,
    options: OwnedFixtureProcessOptions = {},
  ): Promise<void> {
    const stopTimeoutMs = options.stopTimeoutMs ?? NATIVE_JOBS_STOP_TIMEOUT_MS;
    const killTimeoutMs = options.killTimeoutMs ?? NATIVE_JOBS_KILL_TIMEOUT_MS;

    if (this.hasExited()) {
      await this.waitForStreamsClosed();
      if (this.cleanupIssues.length > 0) {
        throw new Error(this.diagnostic());
      }
      return;
    }

    if (stopFile) {
      try {
        await writeFile(stopFile, "stop");
      } catch (error) {
        this.cleanupIssues.push(`could not write stop file ${stopFile}: ${errorMessage(error)}`);
      }
    }

    if (await this.waitForExit(stopTimeoutMs)) {
      await this.waitForStreamsClosed();
      if (this.cleanupIssues.length > 0) throw new Error(this.diagnostic());
      return;
    }

    this.signalOwnedChild("SIGTERM");
    if (await this.waitForExit(killTimeoutMs)) {
      await this.waitForStreamsClosed();
      if (this.cleanupIssues.length > 0) throw new Error(this.diagnostic());
      return;
    }

    this.signalOwnedChild("SIGKILL");
    if (await this.waitForExit(killTimeoutMs)) {
      await this.waitForStreamsClosed();
      if (this.cleanupIssues.length > 0) throw new Error(this.diagnostic());
      return;
    }

    await this.waitForStreamsClosed();
    throw new Error(
      `Fixture process did not exit within ${stopTimeoutMs + killTimeoutMs * 2}ms of bounded stop/termination.\n${this.diagnostic()}`,
    );
  }
}

export interface WaitForNativeJobsReadyOptions {
  readyFile: string;
  process: OwnedFixtureProcess;
  timeoutMs?: number;
  pollIntervalMs?: number;
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

export async function waitForNativeJobsReady(
  options: WaitForNativeJobsReadyOptions,
): Promise<NativeJobsFixture> {
  const timeoutMs = options.timeoutMs ?? NATIVE_JOBS_READY_TIMEOUT_MS;
  const pollIntervalMs = options.pollIntervalMs ?? NATIVE_JOBS_READY_POLL_MS;
  const deadline = Date.now() + timeoutMs;
  let lastReadyError: Error | undefined;

  while (true) {
    if (options.process.hasExited()) {
      const diagnostic = await options.process.diagnosticAfterDrain();
      const last = lastReadyError ? `\nLast ready-file error: ${lastReadyError.message}` : "";
      throw new Error(`Fixture exited before reporting ready.\n${diagnostic}${last}`);
    }

    try {
      return await readNativeJobsFixture(options.readyFile);
    } catch (error) {
      lastReadyError = error instanceof Error ? error : new Error(String(error));
    }

    const remaining = deadline - Date.now();
    if (remaining <= 0) {
      const diagnostic = options.process.diagnostic();
      const last = lastReadyError ? `\nLast ready-file error: ${lastReadyError.message}` : "";
      throw new Error(`Fixture did not report ready within ${timeoutMs}ms.\n${diagnostic}${last}`);
    }
    await sleep(Math.min(pollIntervalMs, remaining));
  }
}

export async function disposeNativeJobsFixture(
  process: OwnedFixtureProcess | undefined,
  dir: string | undefined,
  options: OwnedFixtureProcessOptions = {},
): Promise<void> {
  const failures: string[] = [];
  if (process) {
    try {
      await process.stopAndTerminate(dir ? path.join(dir, "stop") : undefined, options);
    } catch (error) {
      failures.push(`process cleanup failed: ${errorMessage(error)}`);
    }
  }
  if (dir) {
    try {
      await rm(dir, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 });
    } catch (error) {
      failures.push(`temp directory cleanup failed: ${errorMessage(error)}`);
    }
  }
  if (failures.length > 0) {
    throw new Error(failures.join("\n"));
  }
}
