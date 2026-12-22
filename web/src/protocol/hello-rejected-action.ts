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
  const parsed = HelloRejectedActionSchema.safeParse(raw);
  if (!parsed.success) return undefined;
  let url: URL;
  try {
    url = new URL(parsed.data.url.trim());
  } catch {
    return undefined;
  }
  if (url.protocol !== "http:" && url.protocol !== "https:") {
    return undefined;
  }
  return parsed.data.label !== undefined
    ? { type: "open_url", url: url.href, label: parsed.data.label }
    : { type: "open_url", url: url.href };
}
