import { z } from "zod";

export const HELLO_REJECTED_ACTION_URL_MAX = 2048;
export const HELLO_REJECTED_ACTION_LABEL_MAX = 120;

export const HelloRejectedOpenUrlActionSchema = z.object({
  type: z.literal("open_url"),
  url: z.string().min(1).max(HELLO_REJECTED_ACTION_URL_MAX),
  label: z.string().min(1).max(HELLO_REJECTED_ACTION_LABEL_MAX).optional(),
});

export const HelloRejectedActionSchema = z.discriminatedUnion("type", [
  HelloRejectedOpenUrlActionSchema,
]);

export type HelloRejectedOpenUrlAction = z.infer<typeof HelloRejectedOpenUrlActionSchema>;
export type HelloRejectedAction = z.infer<typeof HelloRejectedActionSchema>;

/** Validates a refusal action at a boundary, allowing only `http:` and `https:` destinations. */
export function parseHelloRejectedAction(raw: unknown): HelloRejectedAction | undefined {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return undefined;
  const candidate = raw as { type?: unknown; url?: unknown; label?: unknown };
  if (candidate.type !== "open_url" || typeof candidate.url !== "string") return undefined;
  const trimmedUrl = candidate.url.trim();
  if (trimmedUrl.length === 0 || trimmedUrl.length > HELLO_REJECTED_ACTION_URL_MAX) {
    return undefined;
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmedUrl);
  } catch {
    return undefined;
  }
  const protocol = parsed.protocol.toLowerCase();
  if (protocol !== "http:" && protocol !== "https:") return undefined;
  let label: string | undefined;
  if (typeof candidate.label === "string") {
    const trimmedLabel = candidate.label.trim();
    if (trimmedLabel.length > 0) {
      label = trimmedLabel.slice(0, HELLO_REJECTED_ACTION_LABEL_MAX);
    }
  }
  return label !== undefined
    ? { type: "open_url", url: parsed.href, label }
    : { type: "open_url", url: parsed.href };
}
