import { expect, type Page, type WebSocketRoute } from "@playwright/test";
import { wsRoutePatternForPort } from "./daemon-port";

export async function interruptibleHost(page: Page, port: number) {
  const sockets = new Set<WebSocketRoute>();
  let paused = false;
  let creates = 0;
  const held: Array<() => void> = [];
  let holdPairingOffer = false;
  const pairingOffers: Array<() => void> = [];
  await page.routeWebSocket(wsRoutePatternForPort(String(port)), (socket) => {
    const server = socket.connectToServer();
    sockets.add(socket);
    server.onMessage((message) => {
      if (holdPairingOffer && message.toString().includes("daemon.get_pairing_offer.response")) {
        pairingOffers.push(() => socket.send(message));
      } else socket.send(message);
    });
    socket.onMessage((message) => {
      const text = message.toString();
      if (text.includes("access.invitation.create.request")) creates++;
      if (
        paused &&
        text.includes("access.accounts.list.request") &&
        text.includes('"observe":true')
      ) {
        held.push(() => server.send(message));
      } else server.send(message);
    });
  });
  return {
    async interrupt() {
      paused = true;
      const active = [...sockets];
      sockets.clear();
      await Promise.all(active.map((socket) => socket.close({ code: 1012 })));
      await expect.poll(() => held.length).toBeGreaterThan(0);
    },
    resume() {
      paused = false;
      held.splice(0).forEach((send) => send());
    },
    holdPairingOffer() {
      holdPairingOffer = true;
    },
    async releasePairingOffer(checkWhileHeld: () => Promise<void>) {
      await expect.poll(() => pairingOffers.length).toBeGreaterThan(0);
      await checkWhileHeld();
      holdPairingOffer = false;
      pairingOffers.splice(0).forEach((send) => send());
    },
    creates: () => creates,
  };
}
