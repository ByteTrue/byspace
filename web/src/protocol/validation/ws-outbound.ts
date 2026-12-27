import type { z } from "zod";
import { WSOutboundMessageSchema } from "../generated/validation/ws-outbound.aot.js";
import { generatedOutboundProtocolSchemas } from "../generated/domains/index.gen.js";
import type { GeneratedOutboundProtocolMessageType } from "../generated/domains/index.gen.js";
import { ValidationError } from "../generated/domains/shared.gen.js";
import type { ValidationResult } from "../generated/domains/shared.gen.js";
import { normalizeWSOutboundMessage } from "../messages.js";
import type {
  SessionOutboundMessageRaw,
  WSOutboundMessage,
  WSOutboundMessageRaw,
} from "../messages.js";

type WSOutboundValidationResult =
  | { success: true; data: WSOutboundMessage }
  | { success: false; error: z.ZodError | ValidationError };

type RawWSOutboundValidationResult =
  | { success: true; data: WSOutboundMessageRaw }
  | { success: false; error: z.ZodError };

interface WSOutboundGeneratedValidator {
  safeParse(input: unknown): RawWSOutboundValidationResult;
}

interface GeneratedOutboundSchema {
  safeParse(input: unknown): ValidationResult<unknown>;
}

// zod-aot emits runtime JavaScript from WSOutboundMessageSchema but not its TypeScript surface.
// The shipped validator routes every migrated session response/event through the generated
// contract validators in web/src/protocol/generated/domains; only the outer envelope controls
// and the explicitly unsupported project.config messages stay on the zod-aot fallback.
const wsOutboundFallbackValidator = WSOutboundMessageSchema as WSOutboundGeneratedValidator;

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isGeneratedOutboundMessageType(
  type: string,
): type is GeneratedOutboundProtocolMessageType {
  return Object.prototype.hasOwnProperty.call(generatedOutboundProtocolSchemas, type);
}

function generatedSchemaFor(type: string): GeneratedOutboundSchema | null {
  if (!isGeneratedOutboundMessageType(type)) return null;
  return generatedOutboundProtocolSchemas[type];
}

export function validateWSOutboundMessage(input: unknown): WSOutboundValidationResult {
  if (
    isRecord(input) &&
    input.type === "session" &&
    isRecord(input.message) &&
    typeof input.message.type === "string"
  ) {
    const schema = generatedSchemaFor(input.message.type);
    if (schema) {
      const parsed = schema.safeParse(input.message);
      if (!parsed.success) {
        return { success: false, error: new ValidationError(parsed.error.issues) };
      }
      // The generated wire type and the canonical inferred type differ only where a retained
      // schema declares a custom z.ZodType annotation (for example AgentStreamEventPayload).
      return {
        success: true,
        data: normalizeWSOutboundMessage({
          type: "session",
          message: parsed.data as SessionOutboundMessageRaw,
        }),
      };
    }
  }
  const parsed = wsOutboundFallbackValidator.safeParse(input);
  if (!parsed.success) return parsed;
  return { success: true, data: normalizeWSOutboundMessage(parsed.data) };
}
