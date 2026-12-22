import {
  decodeFileTransferFrame,
  FileTransferOpcode,
  type FileTransferFrame,
} from "./file-transfer.js";
import {
  decodeTerminalStreamFrame,
  TerminalStreamOpcode,
  type TerminalStreamFrame,
} from "./terminal.js";
import { decodeTunnelFrame, TunnelFrameOpcode, type TunnelFrame } from "./tunnel.js";
import { decodeDiffFrame, DiffOpcode, type DiffFrame } from "./diff.js";
import { decodeHostRouteFrame, HOST_ROUTE_OPCODE, type HostRouteFrame } from "./host-route.js";

export type BinaryFrame =
  | { kind: "terminal"; frame: TerminalStreamFrame }
  | { kind: "file_transfer"; frame: FileTransferFrame }
  | { kind: "tunnel"; frame: TunnelFrame }
  | { kind: "diff"; frame: DiffFrame }
  | { kind: "host_route"; frame: HostRouteFrame };

export function decodeBinaryFrame(bytes: Uint8Array): BinaryFrame | null {
  if (bytes[0] === HOST_ROUTE_OPCODE) {
    const frame = decodeHostRouteFrame(bytes);
    return frame ? { kind: "host_route", frame } : null;
  }
  return decodeOtherBinaryFrame(bytes);
}

function decodeOtherBinaryFrame(bytes: Uint8Array): BinaryFrame | null {
  switch (bytes[0]) {
    case TerminalStreamOpcode.Output:
    case TerminalStreamOpcode.Input:
    case TerminalStreamOpcode.Resize:
    case TerminalStreamOpcode.Snapshot:
    case TerminalStreamOpcode.Restore: {
      const frame = decodeTerminalStreamFrame(bytes);
      return frame ? { kind: "terminal", frame } : null;
    }
    case FileTransferOpcode.FileBegin:
    case FileTransferOpcode.FileChunk:
    case FileTransferOpcode.FileEnd: {
      const frame = decodeFileTransferFrame(bytes);
      return frame ? { kind: "file_transfer", frame } : null;
    }
    case TunnelFrameOpcode.DataUpstream:
    case TunnelFrameOpcode.DataDownstream:
    case TunnelFrameOpcode.Close: {
      const frame = decodeTunnelFrame(bytes);
      return frame ? { kind: "tunnel", frame } : null;
    }
    case DiffOpcode.Begin:
    case DiffOpcode.Bodies:
    case DiffOpcode.End: {
      const frame = decodeDiffFrame(bytes);
      return frame ? { kind: "diff", frame } : null;
    }
    default:
      return null;
  }
}
