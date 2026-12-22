import type { ConnectionOffer } from "@/protocol/connection-offer";
import {
  findReplacedRelayKey,
  hostHasConnection,
  relayConnectionFromOffer,
  type HostProfile,
} from "@/types/host-connection";

export type HostConfirmationQuestion = {
  serverId: string;
  keyFingerprint: string;
  relayEndpoint: string;
} & (
  | { kind: "newHost" }
  | { kind: "changedConnection"; savedLabel: string }
  | { kind: "keyChanged"; savedLabel: string; savedKeyFingerprint: string }
);

export type HostConfirmationRequest = HostConfirmationQuestion & { id: number };

interface PendingConfirmation {
  request: HostConfirmationRequest;
  resolve: (approved: boolean) => void;
}

export class HostConfirmations {
  private pending: PendingConfirmation | null = null;
  private nextRequestId = 1;
  private listeners = new Set<() => void>();

  getPending(): HostConfirmationRequest | null {
    return this.pending?.request ?? null;
  }

  subscribe(listener: () => void): () => void {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  }

  answer(input: { requestId: number; approved: boolean }): void {
    const current = this.pending;
    if (!current || current.request.id !== input.requestId) return;
    this.pending = null;
    this.emit();
    current.resolve(input.approved);
  }

  confirmLink(offer: ConnectionOffer, savedHosts: HostProfile[]): Promise<boolean> {
    const question = describeLink(offer, savedHosts);
    if (!question) return Promise.resolve(true);
    return this.ask({ ...question, id: this.nextRequestId++ });
  }

  private ask(request: HostConfirmationRequest): Promise<boolean> {
    this.pending?.resolve(false);
    return new Promise<boolean>((resolve) => {
      this.pending = { request, resolve };
      this.emit();
    });
  }

  private emit(): void {
    for (const listener of this.listeners) listener();
  }
}

function describeLink(
  offer: ConnectionOffer,
  savedHosts: HostProfile[],
): HostConfirmationQuestion | null {
  const connection = relayConnectionFromOffer(offer);
  const link = {
    serverId: offer.serverId,
    keyFingerprint: formatDaemonKeyFingerprint(connection.daemonPublicKeyB64),
    relayEndpoint: connection.relayEndpoint,
  };
  const savedHost = savedHosts.find((host) => host.serverId === offer.serverId);
  if (!savedHost) return { ...link, kind: "newHost" };
  const replacedKey = findReplacedRelayKey(savedHost.connections, connection.daemonPublicKeyB64);
  if (replacedKey !== null) {
    return {
      ...link,
      kind: "keyChanged",
      savedLabel: savedHost.label,
      savedKeyFingerprint: formatDaemonKeyFingerprint(replacedKey),
    };
  }
  if (hostHasConnection(savedHost, connection)) return null;
  return { ...link, kind: "changedConnection", savedLabel: savedHost.label };
}

function formatDaemonKeyFingerprint(daemonPublicKeyB64: string): string {
  const normalized = daemonPublicKeyB64.replace(/[^A-Za-z0-9]/g, "");
  const group = (value: string): string => value.replace(/(.{4})/g, "$1 ").trim();
  if (normalized.length <= 16) return group(normalized);
  return `${group(normalized.slice(0, 8))} … ${group(normalized.slice(-8))}`;
}
