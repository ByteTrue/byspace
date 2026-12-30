export * from "@byspace/client/internal/daemon-client";
import { DaemonClient as Client } from "@byspace/client/internal/daemon-client";
import type { PluginListingDetail, PluginListingIndex } from "@getpaseo/protocol/plugin-registry";
import type {
  PluginListItem,
  PluginLogEntry,
  PluginSourceStatusItem,
  PluginSourceUpdateItem,
  PluginUpdateSelection,
  PluginUpdateProposal,
  PluginUpdatePreview,
  PluginUpdateResult,
} from "@getpaseo/protocol/messages";

// Used exclusively by the retained Node CLI and upstream test harnesses.
export class DaemonClient extends Client {
  async connectHub(
    hubUrl: string,
    token: string,
    permissions: readonly string[] = [],
    requestId?: string,
  ) {
    this.requireHubRelationshipSupport();
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "hub.management.daemon.connect.request", hubUrl, token, permissions },
      responseType: "hub.management.daemon.connect.response",
    });
  }

  async updateHubPermissions(
    input: { grant?: readonly string[]; revoke?: readonly string[] },
    requestId?: string,
  ) {
    this.requireHubRelationshipSupport();
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "hub.management.daemon.permissions.update.request",
        grant: input.grant ?? [],
        revoke: input.revoke ?? [],
      },
      responseType: "hub.management.daemon.permissions.update.response",
    });
  }

  async getHubStatus(requestId?: string) {
    this.requireHubRelationshipSupport();
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "hub.management.daemon.get_status.request" },
      responseType: "hub.management.daemon.get_status.response",
    });
  }

  async disconnectHub(force = false, requestId?: string) {
    this.requireHubRelationshipSupport();
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "hub.management.daemon.disconnect.request", force },
      responseType: "hub.management.daemon.disconnect.response",
    });
  }

  private requireHubRelationshipSupport(): void {
    // COMPAT(hubRelationship): added in v0.1.X, drop the gate when floor >= v0.1.X.
    if (this.hostFeatures()?.hubRelationship !== true) {
      throw new Error("Update the host to use Hub relationship management.");
    }
  }

  async listPlugins(): Promise<PluginListItem[]> {
    const requestId = this.createRequestId();
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "plugin.list.request", requestId },
      responseType: "plugin.list.response",
    });
    return payload.plugins;
  }

  async getPluginLogs(pluginId: string): Promise<PluginLogEntry[]> {
    const requestId = this.createRequestId();
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "plugin.logs.get.request", requestId, pluginId },
      responseType: "plugin.logs.get.response",
    });
    return payload.entries;
  }

  async installDirectoryPlugin(path: string, id?: string): Promise<PluginListItem> {
    const requestId = this.createRequestId();
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "plugin.directory.install.request", requestId, path, ...(id ? { id } : {}) },
      responseType: "plugin.directory.install.response",
    });
    return payload.plugin;
  }

  async installPluginSource(input: {
    source: string;
    id?: string;
    ref?: string;
  }): Promise<PluginListItem> {
    const requestId = this.createRequestId();
    // COMPAT(pluginSourceInstallation): added in v0.8.0; remove after 2027-03-16 once daemon floor supports source identifiers.
    if (this.hostFeatures()?.pluginSourceInstallation !== true) {
      throw new Error("Update the host to install plugin sources.");
    }
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "plugin.source.install.request",
        requestId,
        source: input.source,
        ...(input.id ? { id: input.id } : {}),
        ...(input.ref ? { ref: input.ref } : {}),
      },
      responseType: "plugin.source.install.response",
      timeout: 5 * 60 * 1000,
    });
    return payload.plugin;
  }

  async getPluginSourceStatus(pluginId?: string): Promise<PluginSourceStatusItem[]> {
    const requestId = this.createRequestId();
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "plugin.source.status.request",
        requestId,
        ...(pluginId ? { pluginId } : {}),
      },
      responseType: "plugin.source.status.response",
    });
    return payload.plugins;
  }

  private requirePluginRegistry(): void {
    // COMPAT(pluginRegistry): added in v0.16.0; remove after 2027-05-15 once daemon floor proxies the registry.
    if (this.hostFeatures()?.pluginRegistry !== true)
      throw new Error("Update the host to browse plugins.");
  }

  /** The host's default plugin registry directory. */
  async listPluginRegistry(): Promise<PluginListingIndex> {
    this.requirePluginRegistry();
    const requestId = this.createRequestId();
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "plugin.registry.list.request", requestId },
      responseType: "plugin.registry.list.response",
      timeout: 60_000,
    });
    return payload.index;
  }

  /** One registry listing with its overview. */
  async getRegistryPlugin(id: string): Promise<PluginListingDetail> {
    this.requirePluginRegistry();
    const requestId = this.createRequestId();
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "plugin.registry.get.request", requestId, id },
      responseType: "plugin.registry.get.response",
      timeout: 60_000,
    });
    return payload.plugin;
  }

  private requirePluginUpdates(): void {
    // COMPAT(pluginSourceUpdates): added in v0.8.0; remove after 2027-03-16 once daemon floor supports reviewed updates.
    if (this.hostFeatures()?.pluginSourceUpdates !== true)
      throw new Error("Update the host to review plugin updates.");
  }

  async previewPluginUpdates(
    input: { pluginId?: string; target?: PluginUpdateSelection } = {},
  ): Promise<PluginUpdatePreview[]> {
    this.requirePluginUpdates();
    const requestId = this.createRequestId();
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "plugin.source.update.preview.request", requestId, ...input },
      responseType: "plugin.source.update.preview.response",
      timeout: 300_000,
    });
    return payload.plugins;
  }

  async applyPluginUpdates(proposals: PluginUpdateProposal[]): Promise<PluginUpdateResult[]> {
    this.requirePluginUpdates();
    const requestId = this.createRequestId();
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "plugin.source.update.apply.request", requestId, proposals },
      responseType: "plugin.source.update.apply.response",
      timeout: 300_000,
    });
    return payload.plugins;
  }

  async updatePluginSources(pluginId?: string): Promise<PluginSourceUpdateItem[]> {
    const requestId = this.createRequestId();
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: {
        type: "plugin.source.update.request",
        requestId,
        ...(pluginId ? { pluginId } : {}),
      },
      responseType: "plugin.source.update.response",
    });
    return payload.plugins;
  }

  async inspectDirectoryPlugin(path: string): Promise<{ id: string }> {
    const requestId = this.createRequestId();
    return this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "plugin.directory.inspect.request", requestId, path },
      responseType: "plugin.directory.inspect.response",
    });
  }

  async reloadPlugin(pluginId: string): Promise<PluginListItem> {
    return this.managePlugin("reload", pluginId);
  }

  async enablePlugin(pluginId: string): Promise<PluginListItem> {
    return this.managePlugin("enable", pluginId);
  }

  async disablePlugin(pluginId: string): Promise<PluginListItem> {
    return this.managePlugin("disable", pluginId);
  }

  async setPluginRequired(pluginId: string, required: boolean): Promise<PluginListItem> {
    // COMPAT(pluginRequired): added in v0.20.4, remove gate after 2027-06-09 once daemon floor supports required plugins.
    if (this.hostFeatures()?.pluginRequired !== true) {
      throw new Error("Update the host to configure required plugins.");
    }
    const requestId = this.createRequestId();
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "plugin.set_required.request", requestId, pluginId, required },
      responseType: "plugin.set_required.response",
    });
    return payload.plugin;
  }

  async removePlugin(pluginId: string): Promise<void> {
    const requestId = this.createRequestId();
    await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: "plugin.remove.request", requestId, pluginId },
      responseType: "plugin.remove.response",
    });
  }

  private async managePlugin(
    action: "reload" | "enable" | "disable",
    pluginId: string,
  ): Promise<PluginListItem> {
    const requestId = this.createRequestId();
    const payload = await this.sendCorrelatedSessionRequest({
      requestId,
      message: { type: `plugin.${action}.request`, requestId, pluginId },
      responseType: `plugin.${action}.response`,
      // Reload tears the plugin down and starts it again before the daemon answers, and it queues
      // behind other plugin lifecycle work. Wait for that answer instead of failing the reload at
      // the request deadline while the daemon keeps loading it.
      ...(action === "reload" ? { timeout: 0 } : {}),
    });
    return payload.plugin;
  }
}
