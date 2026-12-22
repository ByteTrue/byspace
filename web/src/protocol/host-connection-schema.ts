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

export const RemoteSshHostConnectionSchema = z.object({
  id: z.string(),
  type: z.literal("remoteSsh"),
  host: z.string().min(1),
  sshPort: z.number().int().min(1).max(65535).optional(),
  daemonPort: z.number().int().min(1).max(65535).optional(),
});

export const RoutedHostConnectionSchema = z.object({
  id: z.string(),
  type: z.literal("routed"),
  originServerId: z.string().min(1),
});

export type RemoteSshHostConnection = z.input<typeof RemoteSshHostConnectionSchema>;
export type RoutedHostConnection = z.input<typeof RoutedHostConnectionSchema>;
