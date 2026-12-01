import { compile } from "zod-aot";
import { WSOutboundMessageSchema as SourceWSOutboundMessageSchema } from "../messages.js";

export const WSOutboundMessageSchema = compile(SourceWSOutboundMessageSchema);
