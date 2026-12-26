import type { z } from "zod";
import { WSOutboundMessageSchema } from "../generated/validation/ws-outbound.aot.js";
import { normalizeWSOutboundMessage } from "../messages.js";
import type { WSOutboundMessage, WSOutboundMessageRaw } from "../messages.js";

type WSOutboundValidationResult =
  | { success: true; data: WSOutboundMessage }
  | { success: false; error: z.ZodError };

type RawWSOutboundValidationResult =
  | { success: true; data: WSOutboundMessageRaw }
  | { success: false; error: z.ZodError };

interface WSOutboundGeneratedValidator {
  safeParse(input: unknown): RawWSOutboundValidationResult;
}

// zod-aot emits runtime JavaScript from WSOutboundMessageSchema but not its TypeScript surface.
// The validator stays structural; consumer defaults and fallbacks run in normalizeWSOutboundMessage
// after validation. Protocol regression tests cover the patched compiler cases behind this boundary.
const wsOutboundValidator = WSOutboundMessageSchema as WSOutboundGeneratedValidator;

export function validateWSOutboundMessage(input: unknown): WSOutboundValidationResult {
  const parsed = wsOutboundValidator.safeParse(input);
  if (!parsed.success) return parsed;
  return { success: true, data: normalizeWSOutboundMessage(parsed.data) };
}
