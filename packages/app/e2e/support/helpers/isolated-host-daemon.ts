import { test } from "@playwright/test";

// Type contracts keep unported browser assertions checked. They cannot start a
// published server, attach to an installed host or run a CLI from PATH.
function unsupported(): never {
  const reason = "Needs a dedicated Go fixture. Run npm run test:workspace for local Go flows.";
  test.fixme(true, reason);
  throw new Error(reason);
}

export async function runBuiltCli(_args: string[]): Promise<string> {
  return unsupported();
}

export interface IsolatedHostDaemon {
  serverId: string;
  port: number;
  paseoHome: string;
  home: string;
  getPid(): number | undefined;
  restart(): Promise<void>;
  close(): Promise<void>;
}

/** Who can get into this host, as `paseo access ls` reports it. */
export async function readAccessList(_daemon: IsolatedHostDaemon): Promise<{
  accounts: { label: string; devices: { id: string }[] }[];
  invitations: { id: string; target: string }[];
}> {
  return unsupported();
}

export interface IsolatedHostDaemonOptions {
  /** Written to the daemon's config.json; `mutableRelay` adds `daemon.relay` to it. */
  config?: { daemon?: Record<string, unknown>; [key: string]: unknown };
  environment?: Record<string, string | undefined>;
  /** Give the daemon a throwaway HOME and blank provider logins (default true). */
  isolateHome?: boolean;
  mutableRelay?: {
    enabled: boolean;
    /** Null leaves the relay BySpace hosts, for a test that keeps Relay off until it picks another. */
    endpoint?: string | null;
  };
  paseoHome?: string;
  preserveHome?: boolean;
  publishedVersion?: string;
}

export async function startIsolatedHostDaemon(
  _serverId: string,
  _options: IsolatedHostDaemonOptions = {},
): Promise<IsolatedHostDaemon> {
  return unsupported();
}
