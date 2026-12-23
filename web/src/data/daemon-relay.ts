export function daemonRelayStatusQueryKey(serverId: string) {
  return ["daemon-relay-status", serverId] as const;
}
