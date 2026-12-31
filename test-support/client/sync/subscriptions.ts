import { randomUUID } from "node:crypto";
import type { SessionInboundMessage, SessionOutboundMessage } from "@getpaseo/protocol/messages";

export interface OwnedSubscription {
  responseId: string;
  signal: AbortSignal;
  release(): Promise<void>;
  emit(message: SessionOutboundMessage): void;
}

// One test transport per connection. No network listener or daemon state.
export class SessionDelivery {
  private readonly active = new Map<string, OwnedSubscription>();
  private closed = false;

  constructor(private readonly deliver: (message: SessionOutboundMessage) => void) {}

  async request(_socket: object, _message: SessionInboundMessage, run: () => Promise<void>) {
    if (!this.closed) await run();
  }

  begin(
    _prefix: string,
    _requested: string | undefined,
    detach: () => void,
    _key: string,
    policy?: { allow: () => boolean },
  ): OwnedSubscription {
    const responseId = randomUUID();
    const abort = new AbortController();
    const release = async () => {
      if (this.active.delete(responseId)) {
        abort.abort();
        detach();
      }
    };
    const subscription = {
      responseId,
      signal: abort.signal,
      release,
      emit: (message: SessionOutboundMessage) => {
        if (this.closed || abort.signal.aborted || (policy && !policy.allow())) return;
        if (!("payload" in message)) throw new Error("Expected a sync payload");
        this.deliver({
          ...message,
          payload: { ...message.payload, subscriptionId: responseId },
        } as SessionOutboundMessage);
      },
    };
    this.active.set(responseId, subscription);
    return subscription;
  }

  async release(id: string) {
    await this.active.get(id)?.release();
  }
  async close() {
    this.closed = true;
    await Promise.all([...this.active.values()].map((sub) => sub.release()));
  }
}
