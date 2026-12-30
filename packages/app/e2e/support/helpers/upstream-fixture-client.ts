import { DaemonClient, type DaemonClientConfig } from "@getpaseo/client/internal/daemon-client";
import type { MutableDaemonConfigPatch } from "@getpaseo/protocol/messages";

/**
 * The retained upstream daemon uses server-side test fixtures for provider
 * sign-in and workspace lifecycle tests. Only the test runner can arrange
 * those fixtures. Neither the Expo client nor the public SDK imports this file.
 */
export class UpstreamFixtureClient extends DaemonClient {
  constructor(config: DaemonClientConfig) {
    const url = new URL(config.url);
    if (
      url.protocol !== "ws:" ||
      url.hostname !== "127.0.0.1" ||
      !url.port ||
      ["6767", "6867"].includes(url.port)
    ) {
      throw new Error("Upstream fixtures require an isolated loopback daemon.");
    }
    super(config);
  }

  override async patchDaemonConfig(config: MutableDaemonConfigPatch, requestId?: string) {
    if (!("pluginsEnabled" in config) || "plugins" in config || "hub" in config) {
      return super.patchDaemonConfig(config, requestId);
    }
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "set_daemon_config_request", config },
      responseType: "set_daemon_config_response",
    });
  }

  async configureAuthenticationFixture(input: Record<string, unknown>) {
    const requestId = this.createRequestId();
    await this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "plugin.rpc.invoke.request",
        requestId,
        pluginId: "authentication-fixture",
        method: "control",
        input,
      },
      responseType: "plugin.rpc.invoke.response",
    });
  }
}
