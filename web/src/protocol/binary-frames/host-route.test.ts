import { expect, test } from "vitest";
import { decodeBinaryFrame } from "./demux";
import {
  decodeHostRouteFrame,
  encodeHostRouteFrame,
  HOST_ROUTE_OPCODE,
  MAX_HOST_ROUTE_ID_BYTES,
  MAX_ROUTED_PAYLOAD_BYTES,
} from "./host-route";

test("host route binary frames round-trip route ids and payloads", () => {
  const payload = new Uint8Array([1, 2, 3, 250]);
  const wire = encodeHostRouteFrame("route_1", payload);
  expect(wire[0]).toBe(HOST_ROUTE_OPCODE);
  expect(decodeHostRouteFrame(wire)).toEqual({ routeId: "route_1", payload });
  const demuxed = decodeBinaryFrame(wire);
  expect(demuxed?.kind).toBe("host_route");
  expect(demuxed?.kind === "host_route" ? demuxed.frame.routeId : null).toBe("route_1");
  expect(demuxed?.kind === "host_route" ? Array.from(demuxed.frame.payload) : []).toEqual([
    1, 2, 3, 250,
  ]);
});

test("host route decode rejects invalid headers, oversized ids and payloads", () => {
  expect(decodeHostRouteFrame(new Uint8Array([HOST_ROUTE_OPCODE, 0, 0]))).toBeNull();
  expect(decodeHostRouteFrame(new Uint8Array([0x10, 0, 1, 65]))).toBeNull();
  expect(() => encodeHostRouteFrame("", new Uint8Array())).toThrow("Invalid host route ID");
  expect(() =>
    encodeHostRouteFrame("a".repeat(MAX_HOST_ROUTE_ID_BYTES + 1), new Uint8Array()),
  ).toThrow("Invalid host route ID");
  expect(() => encodeHostRouteFrame("r", new Uint8Array(MAX_ROUTED_PAYLOAD_BYTES + 1))).toThrow(
    "Host frame is too large",
  );
  const badLength = new Uint8Array([HOST_ROUTE_OPCODE, 0, 5, 65]);
  expect(decodeHostRouteFrame(badLength)).toBeNull();
});
