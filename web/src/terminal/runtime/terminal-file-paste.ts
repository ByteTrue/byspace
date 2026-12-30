import type { LiveTerminalInputAttempt } from "./terminal-input-attempt";
import { encodeTerminalPaste } from "./terminal-paste";
import { prepareDroppedPathsForTerminal } from "../drop/terminal-file-drop";

export const MAX_TERMINAL_PASTE_FILE_BYTES = 50 * 1024 * 1024;

export type TerminalPasteSource = Pick<File, "name" | "type" | "size" | "arrayBuffer">;

export interface TerminalPasteFile {
  fileName: string;
  mimeType: string;
  bytes: Uint8Array;
}

export type TerminalFilePasteError = "file-too-large" | "file-paste-failed";
export interface TerminalFilePasteProgress {
  uploaded: number;
  total: number;
  cancel: () => void;
}

export async function pasteTerminalFiles(input: {
  files: readonly TerminalPasteSource[];
  attempt: LiveTerminalInputAttempt;
  isBracketedPaste: () => boolean;
  upload: (file: TerminalPasteFile, attempt: LiveTerminalInputAttempt) => Promise<string>;
  progress: (progress: TerminalFilePasteProgress | null) => void;
  fail: (failure: TerminalFilePasteError) => void;
  complete: () => void;
}): Promise<void> {
  const { files, attempt } = input;
  if (!files.length || !attempt.isCurrent()) return;

  if (files.some((file) => file.size > MAX_TERMINAL_PASTE_FILE_BYTES)) {
    input.fail("file-too-large");
    return;
  }

  const controller = new AbortController();
  const abort = () => controller.abort();
  const cancel = () => {
    abort();
    input.progress(null);
  };
  attempt.signal.addEventListener("abort", abort, { once: true });
  const isCurrent = () => !controller.signal.aborted && attempt.isCurrent();
  const uploadAttempt: LiveTerminalInputAttempt = {
    ...attempt,
    signal: controller.signal,
    isCurrent,
    send: (data) => isCurrent() && attempt.send(data),
  };
  const paths: string[] = [];

  try {
    input.progress({ uploaded: 0, total: files.length, cancel });
    for (const file of files) {
      if (!isCurrent()) return;
      const bytes = new Uint8Array(await file.arrayBuffer());
      if (!isCurrent()) return;
      const path = await input.upload(
        {
          fileName: file.name,
          mimeType: file.type || "application/octet-stream",
          bytes,
        },
        uploadAttempt,
      );
      if (!isCurrent()) return;
      paths.push(path);
      input.progress({ uploaded: paths.length, total: files.length, cancel });
    }
    const sent = uploadAttempt.send(
      encodeTerminalPaste({
        text: prepareDroppedPathsForTerminal(paths),
        bracketedPaste: input.isBracketedPaste(),
      }),
    );
    if (sent) input.complete();
    else if (isCurrent()) input.fail("file-paste-failed");
  } catch {
    if (isCurrent()) input.fail("file-paste-failed");
  } finally {
    attempt.signal.removeEventListener("abort", abort);
    input.progress(null);
  }
}
