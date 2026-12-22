import { accessSync, constants, statSync } from "node:fs";
import path from "node:path";

/** Validate the real Node executable, script, and argv before a worker can save them. */
export function checkedNodeFixtureCommand(
  executable: string,
  script: string,
  ...args: string[]
): string[] {
  const command = [executable, script, ...args];
  for (const [index, argument] of command.entries()) {
    if (typeof argument !== "string" || argument.trim() === "" || argument.includes("\0")) {
      throw new Error(`fixture command[${index}]: expected a non-empty string without NUL`);
    }
  }
  for (const [index, file] of [executable, script].entries()) {
    try {
      if (!path.isAbsolute(file) || !statSync(file).isFile()) throw new Error("not a file");
      accessSync(file, index === 0 ? constants.X_OK : constants.R_OK);
    } catch {
      throw new Error(`fixture command[${index}]: expected an accessible absolute file`);
    }
  }
  return command;
}
