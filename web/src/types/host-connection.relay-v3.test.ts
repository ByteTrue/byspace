import { expect, test } from "vitest";
import {
  relayConnectionFromOffer,
  normalizeStoredHostProfile,
  hostConnectionUri,
} from "./host-connection";
import { parseRelayConnectionUri } from "@/protocol/daemon-endpoints";
import { parseDirectConnectionInput } from "@/hosts/direct-connection";

const routeId = "rt-2nrmx77olntinarpfhkhs7win5pheswrd3tjcup6foc3uqkiz4dq";

test("relay connections preserve v3 routeId and protected security mode", () => {
  const parsed = parseRelayConnectionUri(
    `relay://relay.example.com:443/srv_host?key=pk_test&route=${routeId}&ssl=true&security=protected`,
  );
  expect(relayConnectionFromOffer(parsed.offer)).toEqual({
    id: "relay:wss:relay.example.com:443",
    type: "relay",
    relayEndpoint: "relay.example.com:443",
    useTls: true,
    daemonPublicKeyB64: "pk_test",
    routeId,
    minimumSecurityMode: "protected",
  });
  const profile = normalizeStoredHostProfile({
    serverId: "srv_host",
    connections: [
      {
        id: "relay:wss:relay.example.com:443",
        type: "relay",
        relayEndpoint: "relay.example.com:443",
        useTls: true,
        daemonPublicKeyB64: "pk_test",
        routeId,
        minimumSecurityMode: "protected",
      },
    ],
  });
  expect(profile?.connections[0]).toMatchObject({ routeId, minimumSecurityMode: "protected" });
  expect(hostConnectionUri(profile!.connections[0]!, "srv_host")).toBe(
    `relay://relay.example.com:443/srv_host?key=pk_test&route=${routeId}&ssl=true&security=protected`,
  );
});

test("direct connection URI parsing retains v3 routeId and security", () => {
  expect(
    parseDirectConnectionInput(
      `relay://relay.example.com:443/srv_host?key=pk_test&route=${routeId}&ssl=true&security=protected`,
    ),
  ).toMatchObject({
    kind: "relay",
    serverId: "srv_host",
    relayEndpoint: "relay.example.com:443",
    useTls: true,
    daemonPublicKeyB64: "pk_test",
    routeId,
    minimumSecurityMode: "protected",
  });
});
