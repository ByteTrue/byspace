import { spawnSync } from "node:child_process";
import { setTimeout as delay } from "node:timers/promises";

// The audit and parity runners spawn a detached group on POSIX. Its leader can
// exit before its children, even while one of them still holds a stdio pipe.
// Wait for the group, not the leader's close event, before declaring cleanup done.
export async function terminateProcessTree(
  child,
  { platform, env, graceMs = 2_000, signalProcess = process.kill },
) {
  if (child?.pid === undefined) return;
  const { pid } = child;
  if (platform === "win32") {
    if (child.exitCode !== null || child.signalCode !== null) return;
    const result = spawnSync("taskkill", ["/PID", String(pid), "/T", "/F"], {
      env,
      stdio: "ignore",
      windowsHide: true,
    });
    if (result.error || result.status !== 0) child.kill();
    return;
  }

  try {
    signalProcess(-pid, "SIGTERM");
    const deadline = performance.now() + graceMs;
    for (;;) {
      const remaining = deadline - performance.now();
      if (remaining <= 0) break;
      await delay(Math.min(50, remaining));
      signalProcess(-pid, 0);
    }
    signalProcess(-pid, "SIGKILL");
  } catch (error) {
    if (error.code === "ESRCH") return;
    if (child.exitCode === null && child.signalCode === null) child.kill("SIGKILL");
    throw error;
  }
}
