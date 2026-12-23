import { useSyncExternalStore } from "react";

const STORAGE_KEY = "@byspace:host-legacy-notice-v1";

let hosts: string[] = [];
let loaded = false;
const listeners = new Set<() => void>();

function emit(): void {
  for (const listener of listeners) listener();
}

function ensureLoaded(): void {
  if (loaded) return;
  loaded = true;
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY);
    if (!raw) return;
    const parsed: unknown = JSON.parse(raw);
    if (Array.isArray(parsed)) {
      hosts = parsed.filter((item): item is string => typeof item === "string");
    }
  } catch {
    hosts = [];
  }
}

export function setLegacyHostNames(names: string[]): void {
  loaded = true;
  if (names.length === 0) {
    if (hosts.length === 0) return;
    hosts = [];
    try {
      window.localStorage.removeItem(STORAGE_KEY);
    } catch {
      // ignore storage errors
    }
    emit();
    return;
  }
  hosts = [...new Set(names)];
  try {
    window.localStorage.setItem(STORAGE_KEY, JSON.stringify(hosts));
  } catch {
    // ignore storage errors
  }
  emit();
}

export function dismissLegacyHostNotice(): void {
  setLegacyHostNames([]);
}

export function subscribeLegacyHostNotice(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function getLegacyHostNoticeSnapshot(): string[] {
  ensureLoaded();
  return hosts;
}

export function useLegacyHostNotice(): string[] {
  return useSyncExternalStore(
    subscribeLegacyHostNotice,
    getLegacyHostNoticeSnapshot,
    getLegacyHostNoticeSnapshot,
  );
}
