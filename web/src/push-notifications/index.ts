import type { RevokePushNotificationsInput, StartPushNotificationsInput } from "./internal/types";
import {
  enableWebPush,
  getWebPushState,
  isWebPushSupported,
  revokeWebSubscription,
  startWebSubscription,
  subscribeWebPushState,
  type WebPushState,
} from "./internal/web-subscription";

export type { WebPushState };

export function startPushNotifications(input: StartPushNotificationsInput): () => void {
  return startWebSubscription(input);
}

export function revokePushNotifications(input: RevokePushNotificationsInput): Promise<void> {
  return revokeWebSubscription(input);
}

export { enableWebPush, getWebPushState, isWebPushSupported, subscribeWebPushState };
