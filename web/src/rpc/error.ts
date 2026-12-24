export class DaemonRpcError extends Error {
  readonly detail: string;
  readonly requestId: string;
  readonly requestType?: string;
  readonly code?: string;

  constructor(params: { requestId: string; error: string; requestType?: string; code?: string }) {
    const parts = [params.error];
    if (params.requestType) parts.push(`requestType=${params.requestType}`);
    if (params.code) parts.push(`code=${params.code}`);
    super(parts.join(" "));
    this.name = "DaemonRpcError";
    this.detail = params.error;
    this.requestId = params.requestId;
    this.requestType = params.requestType;
    this.code = params.code;
  }
}
