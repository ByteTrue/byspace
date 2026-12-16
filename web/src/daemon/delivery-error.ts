// A transport failure after dispatch is not a rejection. Keep the original
// identity until the daemon can answer a read-only delivery query.
export class DeliveryUnconfirmedError extends Error {
  constructor(cause: unknown) {
    super("Delivery unconfirmed", { cause });
  }
}
