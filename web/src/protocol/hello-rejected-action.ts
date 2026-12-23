import { z } from "zod";
import {
  HELLO_REJECTED_ACTION_LABEL_MAX,
  HELLO_REJECTED_ACTION_URL_MAX,
  HelloRejectedActionSchema,
  type HelloRejectedAction,
} from "@/protocol/messages";

const helloRejectedOpenUrlCandidateSchema = z.object({
  type: z.literal("open_url"),
  url: z.string(),
  label: z.string().optional(),
});

/** Validates a refusal action at a boundary, allowing only `http:` and `https:` destinations. */
export function parseHelloRejectedAction(raw: unknown): HelloRejectedAction | undefined {
  const candidate = helloRejectedOpenUrlCandidateSchema.safeParse(raw);
  if (!candidate.success) return undefined;
  const trimmedUrl = candidate.data.url.trim();
  if (trimmedUrl.length === 0 || trimmedUrl.length > HELLO_REJECTED_ACTION_URL_MAX) {
    return undefined;
  }
  let parsedUrl: URL;
  try {
    parsedUrl = new URL(trimmedUrl);
  } catch {
    return undefined;
  }
  const protocol = parsedUrl.protocol.toLowerCase();
  if (protocol !== "http:" && protocol !== "https:") return undefined;
  let label: string | undefined;
  if (typeof candidate.data.label === "string") {
    const trimmedLabel = candidate.data.label.trim();
    if (trimmedLabel.length > 0) {
      label = trimmedLabel.slice(0, HELLO_REJECTED_ACTION_LABEL_MAX);
    }
  }
  const validated = HelloRejectedActionSchema.safeParse({
    type: "open_url",
    url: parsedUrl.href,
    ...(label !== undefined ? { label } : {}),
  });
  return validated.success ? validated.data : undefined;
}
