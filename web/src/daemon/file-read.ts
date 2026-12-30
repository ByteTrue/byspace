import type { FileReadResult } from "./daemon-connection";

export const fileReadWindow = 512 * 1024;
export const maxFileRead = 50 * 1024 * 1024;

export interface FileReadOptions {
  signal?: AbortSignal;
  image?: { digest: string; bytes: Uint8Array };
}

export async function fileDigest(bytes: Uint8Array): Promise<string> {
  const digest = await crypto.subtle.digest("SHA-256", bytes as Uint8Array<ArrayBuffer>);
  return Array.from(new Uint8Array(digest), (byte) => byte.toString(16).padStart(2, "0")).join("");
}

export async function verifyFileRead(file: FileReadResult, limit: number): Promise<FileReadResult> {
  if (!Number.isSafeInteger(file.size) || file.size < 0 || file.size > limit)
    throw new Error("File is too large to display");
  if (file.kind === "binary" && !file.bytes.length) return file;
  if (file.bytes.byteLength !== file.size) throw new Error("Incomplete file read");
  if (file.revision || file.imageDigest) {
    const digest = await fileDigest(file.bytes);
    const revision = file.revision?.split(":");
    if (
      (revision &&
        (revision.length !== 3 ||
          revision[0] !== String(file.size) ||
          !/^-?\d+$/.test(revision[1] ?? "") ||
          revision[2] !== digest)) ||
      (file.imageDigest && file.imageDigest !== digest)
    )
      throw new Error("Invalid file revision");
    if (file.kind === "image") return { ...file, imageDigest: digest };
  }
  return file;
}
