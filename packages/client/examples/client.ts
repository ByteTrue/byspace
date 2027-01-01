import { homedir } from "node:os";
import { join } from "node:path";
import { createBySpaceClient, type BySpaceClient } from "@byspace/client";
import { createFileDeviceKeyStore } from "@byspace/client/node";

export function createClient(url: string): BySpaceClient {
  return createBySpaceClient({
    url,
    deviceKeyStore: createFileDeviceKeyStore({ byspaceHome: join(homedir(), ".byspace-sdk") }),
    invite: process.env.BYSPACE_SDK_INVITE,
  });
}
