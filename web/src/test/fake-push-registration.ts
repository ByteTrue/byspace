import { vi, type Mock } from "vitest";

export interface FakePushSubscription extends PushSubscription {
  unsubscribe: Mock<() => Promise<boolean>>;
}

export function createFakePushSubscription(input: {
  endpoint: string;
  keys?: { p256dh: string; auth: string };
  onUnsubscribe?: () => void;
}): FakePushSubscription {
  const keys = input.keys ?? { p256dh: "public", auth: "auth" };
  return {
    endpoint: input.endpoint,
    expirationTime: null,
    options: {
      applicationServerKey: new Uint8Array([1, 2, 3]).buffer,
      userVisibleOnly: true,
    },
    getKey: () => null,
    toJSON: () => ({ endpoint: input.endpoint, keys }),
    unsubscribe: vi.fn(async () => {
      input.onUnsubscribe?.();
      return true;
    }),
  };
}

export interface FakePushWorker extends ServiceWorker {
  state: ServiceWorkerState;
  postMessage: Mock<
    (message: unknown, transferOrOptions?: Transferable[] | StructuredSerializeOptions) => void
  >;
}

export function createFakePushWorker(input: {
  state?: ServiceWorkerState;
  scriptURL: string;
  onMessage?: (ports: Transferable[]) => void;
}): FakePushWorker {
  const target = new EventTarget();
  const postMessage = vi.fn(
    (_message: unknown, transferOrOptions?: Transferable[] | StructuredSerializeOptions) => {
      const transfer = Array.isArray(transferOrOptions) ? transferOrOptions : [];
      input.onMessage?.(transfer);
    },
  );
  const worker: FakePushWorker = {
    state: input.state ?? "activated",
    scriptURL: input.scriptURL,
    onstatechange: null,
    onerror: null,
    postMessage,
    addEventListener: target.addEventListener.bind(target),
    removeEventListener: target.removeEventListener.bind(target),
    dispatchEvent: target.dispatchEvent.bind(target),
  };
  return worker;
}

export interface FakePushManager extends PushManager {
  subscribe: Mock<(options?: PushSubscriptionOptionsInit) => Promise<FakePushSubscription>>;
}

export function createFakePushManager(input: {
  getSubscription: () => FakePushSubscription | null;
  subscribe: () => FakePushSubscription;
}): FakePushManager {
  return {
    getSubscription: async () => input.getSubscription(),
    permissionState: async () => "granted",
    subscribe: vi.fn(async () => input.subscribe()),
  };
}

export interface FakePushRegistration extends ServiceWorkerRegistration {
  readonly active: FakePushWorker;
  readonly pushManager: FakePushManager;
  readonly subscription: FakePushSubscription;
  update: Mock<ServiceWorkerRegistration["update"]>;
}

export function createFakePushRegistration(input: {
  scope: string;
  active: FakePushWorker;
  pushManager: FakePushManager;
  subscription: FakePushSubscription;
  installing?: FakePushWorker | null;
}): FakePushRegistration {
  const target = new EventTarget();
  let registration!: FakePushRegistration;
  registration = {
    scope: input.scope,
    active: input.active,
    installing: input.installing ?? null,
    waiting: null,
    pushManager: input.pushManager,
    subscription: input.subscription,
    cookies: {
      getSubscriptions: async () => [],
      subscribe: async () => undefined,
      unsubscribe: async () => undefined,
    },
    navigationPreload: {
      disable: async () => undefined,
      enable: async () => undefined,
      getState: async () => ({ enabled: false, headerValue: "" }),
      setHeaderValue: async () => undefined,
    },
    onupdatefound: null,
    updateViaCache: "imports",
    update: vi.fn<ServiceWorkerRegistration["update"]>(async () => registration),
    getNotifications: async () => [],
    showNotification: async () => undefined,
    unregister: async () => true,
    addEventListener: target.addEventListener.bind(target),
    removeEventListener: target.removeEventListener.bind(target),
    dispatchEvent: target.dispatchEvent.bind(target),
  };
  return registration;
}
