export function daemonPairingOfferQueryKey(serverId: string) {
  return ["daemon-pairing-offer", serverId] as const;
}

export function daemonPairingOfferQrQueryKey(url: string) {
  return ["daemon-pairing-offer-qr", url] as const;
}
