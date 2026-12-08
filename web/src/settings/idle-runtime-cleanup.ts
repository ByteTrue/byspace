import type { MutableDaemonConfig, MutableDaemonConfigPatch } from "@/protocol/messages";

/**
 * The daemon always reports this setting and collects idle runtimes unless it is
 * explicitly false. A null config means the daemon config has not loaded yet,
 * which the card shows as loading rather than as a value.
 */
export function isIdleRuntimeCleanupEnabled(config: MutableDaemonConfig | null): boolean {
  return config?.idleRuntimeCleanup ?? true;
}

export function buildIdleRuntimeCleanupPatch(enabled: boolean): MutableDaemonConfigPatch {
  return { idleRuntimeCleanup: enabled };
}
