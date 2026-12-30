import { z } from "zod";
import type { DetectedShell } from "../generated/domains/terminal-messages.gen.js";
import { TerminalActivitySchema } from "../terminal-activity.js";

// ============================================================================
// Terminal Messages
// ============================================================================

export const ListTerminalsRequestSchema = z.object({
  type: z.literal("terminal.list.request"),
  cwd: z.string().optional(),
  workspaceId: z.string().optional(),
  requestId: z.string(),
});

export const SubscribeTerminalsRequestSchema = z.object({
  type: z.literal("terminal.list.subscribe.request"),
  cwd: z.string(),
  workspaceId: z.string().optional(),
  requestId: z.string(),
});

export const UnsubscribeTerminalsRequestSchema = z.object({
  type: z.literal("terminal.list.unsubscribe.request"),
  cwd: z.string(),
  workspaceId: z.string().optional(),
  requestId: z.string(),
});

const TerminalColorSchema = z.string().regex(/^#[0-9a-fA-F]{6}$/);
const TerminalDefaultColorsSchema = z.object({
  foreground: TerminalColorSchema,
  background: TerminalColorSchema,
  cursor: TerminalColorSchema,
});

export const CreateTerminalRequestSchema = z.object({
  type: z.literal("terminal.create.request"),
  cwd: z.string(),
  workspaceId: z.string().optional(),
  name: z.string().optional(),
  agentId: z.string().optional(),
  command: z.string().optional(),
  args: z.array(z.string()).optional(),
  defaultColors: TerminalDefaultColorsSchema.optional(),
  // Optional initial PTY size for programmatic callers. The app uses the pane-focus resize claim
  // instead; without an initial size the daemon starts at 80x24.
  size: z
    .object({
      rows: z.number().int().positive().max(4096),
      cols: z.number().int().positive().max(4096),
    })
    .optional(),
  requestId: z.string(),
});

export const RenameTerminalRequestSchema = z.object({
  type: z.literal("terminal.rename.request"),
  terminalId: z.string(),
  title: z.string(),
  requestId: z.string(),
});

export const TerminalShellDetectRequestSchema = z.object({
  type: z.literal("terminal.shell.detect.request"),
  requestId: z.string(),
});

/** A shell executable the daemon found installed on the host machine. */
export const DetectedShellSchema = z.object({
  path: z.string(),
  name: z.string(),
});

export type { DetectedShell };

export const TerminalShellDetectResponseSchema = z.object({
  type: z.literal("terminal.shell.detect.response"),
  payload: z.object({
    /** Installed shells on the host, deduped by path. */
    shells: z.array(DetectedShellSchema),
    /** What the daemon would use right now with no configured shell. */
    resolvedDefault: z.string(),
    /** The configured `daemon.terminalDefaultShell`, absent in auto mode. */
    configured: z.string().optional(),
    error: z.string().nullable(),
    requestId: z.string(),
  }),
});

export const WorkspaceScriptListRequestSchema = z.object({
  type: z.literal("workspace.script.list.request"),
  workspaceId: z.string(),
  requestId: z.string(),
});

export const WorkspaceScriptStartRequestSchema = z.object({
  type: z.literal("workspace.script.start.request"),
  workspaceId: z.string(),
  scriptName: z.string(),
  requestId: z.string(),
});

export const WorkspaceScriptStopRequestSchema = z.object({
  type: z.literal("workspace.script.stop.request"),
  workspaceId: z.string(),
  scriptName: z.string(),
  requestId: z.string(),
});

export const WorkspaceScriptTunnelOpenRequestSchema = z.object({
  type: z.literal("workspace.script.tunnel.open.request"),
  workspaceId: z.string(),
  scriptName: z.string(),
  providerId: z.string().min(1).max(256),
  requestId: z.string(),
});

export const WorkspaceScriptTunnelCloseRequestSchema = z.object({
  type: z.literal("workspace.script.tunnel.close.request"),
  workspaceId: z.string(),
  scriptName: z.string(),
  requestId: z.string(),
});

export const SubscribeTerminalRequestSchema = z.object({
  type: z.literal("terminal.subscribe.request"),
  terminalId: z.string(),
  requestId: z.string(),
  restore: z
    .object({
      mode: z.enum(["live", "visible-snapshot", "full-snapshot"]),
      // Resume the PTY session rather than replaying a snapshot; absent means snapshot.
      resume: z.boolean().optional(),
      defaultColors: TerminalDefaultColorsSchema.optional(),
      scrollbackLines: z.number().int().nonnegative().optional(),
      size: z
        .object({
          rows: z.number().int().positive().max(4096),
          cols: z.number().int().positive().max(4096),
        })
        .optional(),
    })
    .optional(),
});

export const UnsubscribeTerminalRequestSchema = z.object({
  type: z.literal("terminal.unsubscribe.request"),
  terminalId: z.string(),
  requestId: z.string(),
});

const TerminalAppMessageSchema = z.discriminatedUnion("type", [
  z.object({ type: z.literal("input"), data: z.string() }),
  z.object({
    type: z.literal("palette"),
    defaultColors: TerminalDefaultColorsSchema,
    intent: z.enum(["claim", "update"]),
  }),
  z.object({
    type: z.literal("resize"),
    rows: z.number().int().positive().max(4096),
    cols: z.number().int().positive().max(4096),
    intent: z.enum(["claim", "update"]),
  }),
  z.object({
    type: z.literal("mouse"),
    row: z.number(),
    col: z.number(),
    button: z.number(),
    action: z.enum(["down", "up", "move"]),
  }),
]);

export const TerminalInputSchema = z.object({
  type: z.literal("terminal.input.request"),
  terminalId: z.string(),
  message: TerminalAppMessageSchema,
  requestId: z.string(),
});

export const KillTerminalRequestSchema = z.object({
  type: z.literal("terminal.kill.request"),
  terminalId: z.string(),
  requestId: z.string(),
});

export const CaptureTerminalRequestSchema = z.object({
  type: z.literal("terminal.capture.request"),
  terminalId: z.string(),
  start: z.number().int().optional(),
  end: z.number().int().optional(),
  stripAnsi: z.boolean().default(true),
  requestId: z.string(),
});

// ============================================================================
// Terminal Outbound Messages
// ============================================================================

const TerminalInfoSchema = z.object({
  id: z.string(),
  name: z.string(),
  cwd: z.string(),
  workspaceId: z.string().optional(),
  title: z.string().optional(),
  activity: TerminalActivitySchema.nullable().optional(),
});

export const TerminalCellSchema = z.object({
  char: z.string(),
  fg: z.number().optional(),
  bg: z.number().optional(),
  fgMode: z.number().optional(),
  bgMode: z.number().optional(),
  bold: z.boolean().optional(),
  italic: z.boolean().optional(),
  underline: z.boolean().optional(),
  dim: z.boolean().optional(),
  inverse: z.boolean().optional(),
  strikethrough: z.boolean().optional(),
});

export const TerminalCursorStyleSchema = z.enum(["block", "underline", "bar"]);

export const TerminalCursorSchema = z.object({
  row: z.number(),
  col: z.number(),
  hidden: z.boolean().optional(),
  style: TerminalCursorStyleSchema.optional(),
  blink: z.boolean().optional(),
});

export const TerminalStateSchema = z.object({
  rows: z.number(),
  cols: z.number(),
  grid: z.array(z.array(TerminalCellSchema)),
  scrollback: z.array(z.array(TerminalCellSchema)),
  cursor: TerminalCursorSchema,
  title: z.string().optional(),
  // Per-row soft-wrap flags aligned 1:1 with `grid` / `scrollback`. `true` means
  // the row continued onto the next row (xterm's GRID_LINE_WRAPPED equivalent),
  // so the client can re-wrap the logical line on resize instead of freezing it
  // at the snapshot width. Snapshots without this metadata use verbatim per-row replay.
  gridWrapped: z.array(z.boolean()).optional(),
  scrollbackWrapped: z.array(z.boolean()).optional(),
  replayPreamble: z.string().optional(),
  pendingBytes: z.string().optional(),
  normalScreen: z
    .object({
      grid: z.array(z.array(TerminalCellSchema)),
      wrapped: z.array(z.boolean()),
      cursor: TerminalCursorSchema,
    })
    .optional(),
});

const LostTerminalSchema = z.object({
  id: z.string(),
  name: z.string(),
  workspaceId: z.string(),
  cleanupPending: z.boolean(),
});

const TerminalListResponsePayloadSchema = z.object({
  lostTerminals: z.array(LostTerminalSchema).optional(),
  cwd: z.string().optional(),
  terminals: z.array(TerminalInfoSchema.partial({ cwd: true })),
  requestId: z.string(),
});

export const ListTerminalsResponseSchema = z.object({
  type: z.literal("terminal.list.response"),
  payload: TerminalListResponsePayloadSchema,
});

export const TerminalListSubscribeResponseSchema = z.object({
  type: z.literal("terminal.list.subscribe.response"),
  payload: TerminalListResponsePayloadSchema,
});

export const TerminalListUnsubscribeResponseSchema = z.object({
  type: z.literal("terminal.list.unsubscribe.response"),
  payload: z.object({
    requestId: z.string(),
    cwd: z.string(),
    workspaceId: z.string().optional(),
  }),
});

export const TerminalUnsubscribeResponseSchema = z.object({
  type: z.literal("terminal.unsubscribe.response"),
  payload: z.object({
    requestId: z.string(),
    terminalId: z.string(),
  }),
});

export const TerminalInputResponseSchema = z.object({
  type: z.literal("terminal.input.response"),
  payload: z.object({
    requestId: z.string(),
    terminalId: z.string(),
  }),
});

export const TerminalsChangedSchema = z.object({
  type: z.literal("terminals_changed"),
  payload: z.object({
    cwd: z.string(),
    lostTerminals: z.array(LostTerminalSchema).optional(),
    terminals: z.array(TerminalInfoSchema.omit({ cwd: true })),
  }),
});

export const CreateTerminalResponseSchema = z.object({
  type: z.literal("terminal.create.response"),
  payload: z.object({
    terminal: TerminalInfoSchema.nullable(),
    error: z.string().nullable(),
    requestId: z.string(),
  }),
});

export const RenameTerminalResponseSchema = z.object({
  type: z.literal("terminal.rename.response"),
  payload: z.object({
    requestId: z.string(),
    success: z.boolean(),
    error: z.string().nullable(),
  }),
});

export const SubscribeTerminalResponseSchema = z.object({
  type: z.literal("terminal.subscribe.response"),
  payload: z.union([
    z.object({
      terminalId: z.string(),
      slot: z.number().int().min(0).max(255),
      error: z.null(),
      requestId: z.string(),
    }),
    z.object({
      terminalId: z.string(),
      error: z.string(),
      requestId: z.string(),
    }),
  ]),
});

export const KillTerminalResponseSchema = z.object({
  type: z.literal("terminal.kill.response"),
  payload: z.object({
    terminalId: z.string(),
    success: z.boolean(),
    requestId: z.string(),
  }),
});

export const CaptureTerminalResponseSchema = z.object({
  type: z.literal("terminal.capture.response"),
  payload: z.object({
    terminalId: z.string(),
    lines: z.array(z.string()),
    totalLines: z.number().int().nonnegative(),
    requestId: z.string(),
  }),
});

export const TerminalStreamExitSchema = z.object({
  type: z.literal("terminal_stream_exit"),
  payload: z.object({
    terminalId: z.string(),
  }),
});

export const TerminalAttentionRequiredSchema = z.object({
  type: z.literal("terminal_attention_required"),
  payload: z.object({
    serverId: z.string().optional(),
    terminalId: z.string(),
    cwd: z.string(),
    workspaceId: z.string().optional(),
    reason: z.enum(["finished", "needs_input"]),
    timestamp: z.string(),
    title: z.string(),
    body: z.string(),
    shouldNotify: z.boolean(),
  }),
});
