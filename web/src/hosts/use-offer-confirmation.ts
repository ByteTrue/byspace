import { useCallback, useRef } from "react";
import type { ConnectionOffer } from "@/protocol/connection-offer";
import { useHostMutations } from "@/runtime/host-runtime";

export function offerApprovalKey(offer: ConnectionOffer): string {
  return JSON.stringify([
    offer.serverId,
    offer.daemonPublicKeyB64,
    offer.relay.endpoint,
    offer.relay.useTls ?? false,
    offer.v === 3 ? offer.relay.routeId : null,
    offer.minimumSecurityMode ?? null,
  ]);
}

/**
 * Remembers the pairing link the user approved for one open pairing flow, so a password retry
 * against the same link does not ask for the host confirmation again.
 */
export function useOfferConfirmation(): {
  confirmOffer: (offer: ConnectionOffer) => Promise<boolean>;
  resetOfferConfirmation: () => void;
} {
  const { confirmHostLink } = useHostMutations();
  const approvedKeyRef = useRef<string | null>(null);

  const confirmOffer = useCallback(
    async (offer: ConnectionOffer): Promise<boolean> => {
      const key = offerApprovalKey(offer);
      if (approvedKeyRef.current === key) return true;
      const confirmed = await confirmHostLink(offer);
      if (confirmed) approvedKeyRef.current = key;
      return confirmed;
    },
    [confirmHostLink],
  );

  const resetOfferConfirmation = useCallback(() => {
    approvedKeyRef.current = null;
  }, []);

  return { confirmOffer, resetOfferConfirmation };
}
