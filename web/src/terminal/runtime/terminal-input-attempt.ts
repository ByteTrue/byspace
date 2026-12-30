export interface LiveTerminalInputAttempt {
  readonly serverId: string;
  readonly workspaceId: string;
  readonly terminalId: string;
  // Aborted when this attempt loses eligibility. Check after every asynchronous boundary.
  readonly signal: AbortSignal;
  // Checks identity, current visibility, permission and connection again at dispatch time.
  isCurrent(): boolean;
  // For already encoded Terminal input. Returns true if submitted to the current transport.
  send(data: string): boolean;
}

const MAX_EARLY_KEYS = 64;
const SAFE_EARLY_KEY = /^[ -~]$/;

// Attach cannot infer the correct encoding from the emulator's previous input mode.
export class TerminalEarlyTyping {
  private keys: string[] = [];

  enqueue(key: string): boolean {
    if (!SAFE_EARLY_KEY.test(key) || this.keys.length >= MAX_EARLY_KEYS) return false;
    this.keys.push(key);
    return true;
  }

  drain(send: (key: string) => void): void {
    const keys = this.keys;
    this.clear();
    for (const key of keys) send(key);
  }

  clear(): void {
    this.keys = [];
  }
}
