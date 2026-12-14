import { createPreviewAttachmentId } from "@/attachments/utils";

export interface AssistantImageAcquisitionCache<T> {
  acquire(key: string, locate: () => Promise<T>): Promise<T>;
  acquireRetained(
    key: string,
    locate: () => Promise<T>,
  ): { promise: Promise<T>; value?: T; release: () => void };
  peek(key: string): T | undefined;
  size(): number;
}

export function createAssistantImageOccurrenceKey(input: {
  agentId: string;
  itemId: string;
}): string {
  return `${input.agentId}:${input.itemId}`;
}

export function createAssistantImageFilePreviewAttachmentId(input: {
  serverId?: string;
  occurrenceKey: string;
  mimeType: string;
  path: string;
  size: number;
  modifiedAt?: string | null;
  contentLength: number;
}): string {
  return createPreviewAttachmentId({
    mimeType: input.mimeType,
    path: input.path,
    size: input.size,
    modifiedAt: input.modifiedAt,
    contentLength: input.contentLength,
    contentKey: `${input.serverId ?? "unknown-server"}:${input.occurrenceKey}`,
  });
}

export function createAssistantImageFileAcquisitionKey(input: {
  serverId?: string;
  occurrenceKey: string;
  cwd: string;
  path: string;
}): string {
  return `file:${input.serverId ?? "unknown-server"}:${input.occurrenceKey}:${input.cwd}:${input.path}`;
}

interface InactiveBytePolicy<T> {
  limit: number;
  sizeOf(value: T): number;
}

export function createAssistantImageAcquisitionCache<T>(input: {
  capacity: number;
  inactiveBytes?: InactiveBytePolicy<T>;
  onRetain?: (value: T) => () => void;
}): AssistantImageAcquisitionCache<T> {
  if (!Number.isInteger(input.capacity) || input.capacity < 1) {
    throw new Error("Assistant image acquisition cache capacity must be a positive integer.");
  }
  interface CacheEntry {
    pending: Promise<T>;
    resolved: boolean;
    value?: T;
    release: (() => void) | null;
    activeConsumers: number;
    byteSize: number;
  }
  const entries = new Map<string, CacheEntry>();

  const evict = (key: string, entry: CacheEntry) => {
    if (entries.get(key) === entry) {
      entries.delete(key);
    }
    entry.release?.();
    entry.release = null;
  };

  function enforceCapacity() {
    const limit = input.inactiveBytes?.limit ?? Infinity;
    let bytes = 0;
    if (input.inactiveBytes) {
      for (const [key, entry] of entries) {
        if (entry.activeConsumers) continue;
        if (entry.byteSize > limit) evict(key, entry);
        else bytes += entry.byteSize;
      }
    }
    for (const [key, entry] of entries) {
      const overCount = entries.size > input.capacity;
      if (!overCount && bytes <= limit) break;
      if (entry.activeConsumers) continue;
      if (!overCount && !entry.byteSize) continue;
      evict(key, entry);
      bytes -= entry.byteSize;
    }
  }

  const acquireEntry = (key: string, locate: () => Promise<T>, retain: boolean): CacheEntry => {
    const cached = entries.get(key);
    if (cached) {
      entries.delete(key);
      entries.set(key, cached);
      if (retain) {
        cached.activeConsumers += 1;
      }
      return cached;
    }
    const pending = locate();
    const entry: CacheEntry = {
      pending,
      resolved: false,
      release: null,
      activeConsumers: retain ? 1 : 0,
      byteSize: 0,
    };
    entries.set(key, entry);
    if (entries.size > input.capacity) enforceCapacity();
    void (async () => {
      try {
        const value = await pending;
        const release = input.onRetain?.(value) ?? null;
        if (entries.get(key) === entry) {
          entry.value = value;
          entry.resolved = true;
          entry.release = release;
          entry.byteSize = input.inactiveBytes?.sizeOf(value) ?? 0;
          // The last subscriber may have left while the URL was being created.
          if (!entry.activeConsumers) enforceCapacity();
        } else {
          release?.();
        }
      } catch {
        evict(key, entry);
      }
    })();
    return entry;
  };

  return {
    acquire(key, locate) {
      return acquireEntry(key, locate, false).pending;
    },
    acquireRetained(key, locate) {
      const entry = acquireEntry(key, locate, true);
      let released = false;
      return {
        promise: entry.pending,
        ...(entry.resolved ? { value: entry.value } : {}),
        release() {
          if (released) {
            return;
          }
          released = true;
          entry.activeConsumers--;
          if (!entry.activeConsumers) enforceCapacity();
        },
      };
    },
    peek(key) {
      const entry = entries.get(key);
      if (!entry?.resolved) {
        return undefined;
      }
      entries.delete(key);
      entries.set(key, entry);
      return entry.value;
    },
    size() {
      return entries.size;
    },
  };
}
