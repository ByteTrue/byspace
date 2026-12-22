import { z } from "zod";

export const DirectTcpHostConnectionSchema = z.object({
  id: z.string(),
  type: z.literal("directTcp"),
  endpoint: z.string(),
  useTls: z.boolean().optional().default(false),
});

export const DirectSocketHostConnectionSchema = z.object({
  id: z.string(),
  type: z.literal("directSocket"),
  path: z.string(),
});

export const DirectPipeHostConnectionSchema = z.object({
  id: z.string(),
  type: z.literal("directPipe"),
  path: z.string(),
});

export type DirectTcpHostConnection = z.input<typeof DirectTcpHostConnectionSchema>;
export type NormalizedDirectTcpHostConnection = z.output<typeof DirectTcpHostConnectionSchema>;
