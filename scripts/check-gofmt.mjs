import { execFileSync } from "node:child_process";

const files = process.argv.slice(2);
if (files.length === 0) {
  process.exit(0);
}

let output;
try {
  output = execFileSync("gofmt", ["-l", "-e", ...files], { encoding: "utf8" });
} catch (error) {
  const stderr = error instanceof Error && "stderr" in error ? String(error.stderr) : "";
  if (stderr) process.stderr.write(stderr);
  process.exit(1);
}

const unformatted = output.trim();
if (unformatted) {
  process.stderr.write(`${unformatted}\n`);
  process.exit(1);
}
