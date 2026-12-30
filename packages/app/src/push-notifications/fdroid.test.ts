import { QueryClient } from "@tanstack/react-query";
import { expect, it, vi } from "vitest";
import { APP_SETTINGS_QUERY_KEY } from "@/hooks/use-settings/storage";
import { getAddHostCapabilities } from "@/hosts/add-host/internal/capabilities";
import { startPushNotifications, supportsPushNotifications } from "./index.native";

vi.mock("expo-constants", () => ({ default: { expoConfig: { extra: { fdroidBuild: true } } } }));
vi.mock("react-native", async (load) => {
  const native = await load<typeof import("react-native")>();
  return { ...native, Platform: { ...native.Platform, OS: "android" } };
});

it("F-Droid never requests an Expo token or offers the QR scanner", () => {
  const queryClient = new QueryClient();
  queryClient.setQueryData(APP_SETTINGS_QUERY_KEY, { notifications: {} });
  const resolveToken = vi.fn(async () => null);
  const stop = startPushNotifications({
    serverId: "test",
    queryClient,
    resolveToken,
    client: {
      isConnected: true,
      getLastServerInfoMessage: () => null,
      registerPushToken: vi.fn(),
      unregisterPushToken: async () => undefined,
      subscribeConnectionStatus: () => () => undefined,
    },
  });
  stop();
  expect(supportsPushNotifications).toBe(false);
  expect(getAddHostCapabilities().scan).toBe(false);
  expect(resolveToken).not.toHaveBeenCalled();
});
