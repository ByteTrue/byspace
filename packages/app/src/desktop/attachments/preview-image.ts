// Only preview objects created here can supply original bytes. A bare blob URL
// is not a reason to read it back. Release the reference with the preview URL.
const previews = new Map<string, { blob: Blob; name: string }>();
const maxOriginalBytes = 16 * 1024 * 1024;

function extension(type: string, header: Uint8Array): string | null {
  const prefix = String.fromCharCode(...header.subarray(0, 12));
  switch (type) {
    case "image/png":
      return prefix.startsWith("\x89PNG\r\n\x1a\n") ? "png" : null;
    case "image/jpeg":
      return prefix.startsWith("\xff\xd8\xff") ? "jpg" : null;
    case "image/gif":
      return /^GIF8[79]a/.test(prefix) ? "gif" : null;
    case "image/webp":
      return prefix.startsWith("RIFF") && prefix.slice(8) === "WEBP" ? "webp" : null;
    default:
      return null;
  }
}

export function createPreviewObjectUrl(blob: Blob, bytes: Uint8Array) {
  const url = URL.createObjectURL(blob);
  const ext = extension(blob.type, bytes);
  if (blob.size <= maxOriginalBytes && ext) previews.set(url, { blob, name: "image." + ext });
  return url;
}
export function releasePreviewObjectUrl(url: string) {
  previews.delete(url);
  URL.revokeObjectURL(url);
}

// The last four characters can encode one, two or three bytes. As with
// atob, accept omitted padding only when the final group is decodable.
export function fitsOriginalBudget(length: number, padding: number): boolean {
  if (!Number.isSafeInteger(length) || length <= 0 || ![0, 1, 2].includes(padding)) return false;
  if (padding ? length % 4 !== 0 : length % 4 === 1) return false;
  return Math.floor(((length - padding) * 3) / 4) <= maxOriginalBytes;
}

function decode(base64: string) {
  const binary = atob(base64);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < bytes.length; i++) bytes[i] = binary.charCodeAt(i);
  return bytes;
}

export function originalPreview(source: string) {
  const tracked = previews.get(source);
  if (tracked) {
    return {
      name: tracked.name,
      blob: () => {
        if (previews.get(source) !== tracked) throw new Error("Preview released");
        return tracked.blob;
      },
    };
  }
  const match = /^data:(image\/(?:png|jpeg|webp|gif));base64,/i.exec(source);
  if (!match) return null;
  const type = match[1]!.toLowerCase();
  const start = match[0].length;
  // Bound the scan before stripping the ASCII whitespace ignored by atob.
  if (source.length - start > 4 * Math.ceil(maxOriginalBytes / 3)) return null;
  const payload = source.slice(start).replace(/[\t\n\f\r ]+/g, "");
  const padding = Number(payload.endsWith("=")) + Number(payload.endsWith("=="));
  if (
    !fitsOriginalBudget(payload.length, padding) ||
    /[^A-Za-z0-9+/]/.test(payload.slice(0, payload.length - padding))
  )
    return null;
  try {
    const ext = extension(type, decode(payload.slice(0, 16)));
    if (!ext) return null;
    return { name: "image." + ext, blob: () => new Blob([decode(payload)], { type }) };
  } catch {
    return null;
  }
}
