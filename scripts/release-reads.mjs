import { execFileSync } from "node:child_process";
import { setTimeout as sleep } from "node:timers/promises";

function transient(error) {
  const detail = [error.stderr, error.message, error.code, error.cause?.code].join(" ");
  const http = detail.match(/\bHTTP (\d{3})\b/i);
  if (http) return /^(408|429|500|502|503|504)$/.test(http[1]);
  return (
    error.name === "TimeoutError" ||
    /\b(EOF|ECONNRESET|ETIMEDOUT|EAI_AGAIN|EPIPE|UND_ERR_(SOCKET|CONNECT_TIMEOUT|HEADERS_TIMEOUT|BODY_TIMEOUT))\b|connection (reset|aborted|timed out)|forcibly closed|TLS handshake timeout|i\/o timeout|context deadline exceeded|temporary failure in name resolution|socket hang up/i.test(
      detail,
    )
  );
}

// Keep mutations (including dispatch) outside this boundary. Retry a whole paginated
// read so a late EOF cannot leave the previous attempt's first page in the result.
export async function retryRead(label, read, pause = sleep) {
  for (let attempt = 1; ; attempt++) {
    try {
      return await read();
    } catch (error) {
      if (attempt >= 4 || !transient(error)) throw error;
      const delay = 1000 * 2 ** (attempt - 1);
      console.warn(`Transient read failure: ${label}; retry ${attempt}/3 in ${delay} ms`);
      await pause(delay);
    }
  }
}

export function readGh(args, execute = execFileSync, pause) {
  const [command, target, ...options] = args;
  const get =
    command === "api" &&
    target.startsWith("repos/") &&
    options.every((arg) => ["--paginate", "--slurp"].includes(arg));
  if (!get && !(command === "run" && target === "list"))
    throw new Error("Expected a read-only gh command");
  return retryRead(
    `gh ${args.slice(0, 2).join(" ")}`,
    () =>
      execute("gh", args, {
        encoding: "utf8",
        stdio: ["ignore", "pipe", "pipe"],
        timeout: 45000,
        maxBuffer: 8 * 1024 * 1024,
      }).trim(),
    pause,
  );
}

export function jobConclusions(jobs) {
  const results = new Map();
  for (const { name, conclusion } of jobs) {
    results.set(name, [...(results.get(name) ?? []), conclusion || "unfinished"]);
  }
  return results;
}

export function remoteTagCommit(output, tag) {
  const ref = `refs/tags/${tag}`;
  const refs = new Map(
    output
      .trim()
      .split(/\r?\n/)
      .map((line) => {
        const [sha, name] = line.split(/\s+/);
        return [name, sha];
      }),
  );
  const sha = refs.get(ref + "^{}") ?? refs.get(ref);
  if (output.trim() && !/^[a-f0-9]{40}$/.test(sha))
    throw new Error(`Unexpected ls-remote result for ${tag}`);
  return sha ?? "";
}
