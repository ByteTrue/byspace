export const DEVICE_AUTH_TRANSCRIPT_PREFIX = "byspace-device-auth/1";

/**
 * The exact bytes a device signs to answer `hello.challenge`. Client and daemon import this one
 * definition; keep it dependency-free.
 */
export function buildDeviceAuthTranscript(input: {
  serverId: string;
  daemonPublicKeyB64: string;
  nonce: string;
}): Uint8Array {
  return new TextEncoder().encode(
    `${DEVICE_AUTH_TRANSCRIPT_PREFIX}\0${input.serverId}\0${input.daemonPublicKeyB64}\0${input.nonce}`,
  );
}
