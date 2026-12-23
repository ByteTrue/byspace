import { describe, expect, it } from "vitest";

import {
  AgentFeatureSchema,
  AgentSnapshotPayloadSchema,
  SessionOutboundMessageSchema,
  SetAgentFeatureRequestMessageSchema,
  SetAgentFeatureResponseMessageSchema,
} from "./messages.js";

describe("agent feature schemas", () => {
  it("parses valid toggle features", () => {
    const parsed = AgentFeatureSchema.parse({
      type: "toggle",
      id: "fast_mode",
      label: "Fast mode",
      description: "Uses lower latency service tier",
      tooltip: "Toggle fast mode",
      icon: "bolt",
      value: true,
    });

    expect(parsed.type).toBe("toggle");
    if (parsed.type !== "toggle") {
      throw new Error("Expected toggle feature");
    }
    expect(parsed.value).toBe(true);
  });

  it("parses valid select features", () => {
    const parsed = AgentFeatureSchema.parse({
      type: "select",
      id: "service_tier",
      label: "Service tier",
      description: "Choose a processing tier",
      tooltip: "Select service tier",
      icon: "gauge",
      value: "flex",
      options: [
        { id: "default", label: "Default", isDefault: true },
        { id: "flex", label: "Flex" },
      ],
    });

    expect(parsed.type).toBe("select");
    if (parsed.type !== "select") {
      throw new Error("Expected select feature");
    }
    expect(parsed.options).toHaveLength(2);
    expect(parsed.value).toBe("flex");
  });

  it("rejects invalid features", () => {
    const invalidDiscriminator = AgentFeatureSchema.safeParse({
      type: "slider",
      id: "fast_mode",
      label: "Fast mode",
      value: true,
    });

    const missingToggleValue = AgentFeatureSchema.safeParse({
      type: "toggle",
      id: "fast_mode",
      label: "Fast mode",
    });

    const missingSelectOptions = AgentFeatureSchema.safeParse({
      type: "select",
      id: "service_tier",
      label: "Service tier",
      value: null,
    });

    expect(invalidDiscriminator.success).toBe(false);
    expect(missingToggleValue.success).toBe(false);
    expect(missingSelectOptions.success).toBe(false);
  });

  it("parses valid requests", () => {
    const parsed = SetAgentFeatureRequestMessageSchema.parse({
      type: "set_agent_feature_request",
      agentId: "agent-123",
      featureId: "fast_mode",
      value: true,
      requestId: "req-123",
    });

    expect(parsed.featureId).toBe("fast_mode");
    expect(parsed.value).toBe(true);
  });

  it("parses valid responses", () => {
    const parsed = SetAgentFeatureResponseMessageSchema.parse({
      type: "set_agent_feature_response",
      payload: {
        requestId: "req-123",
        agentId: "agent-123",
        accepted: true,
        error: null,
      },
    });

    expect(parsed.payload.accepted).toBe(true);
    expect(parsed.payload.error).toBeNull();
  });

  it("accepts features on agent snapshot payloads", () => {
    const parsed = AgentSnapshotPayloadSchema.parse({
      id: "agent-123",
      provider: "codex",
      cwd: "/tmp/project",
      model: "gpt-5",
      features: [
        {
          type: "toggle",
          id: "fast_mode",
          label: "Fast mode",
          tooltip: "Toggle fast mode",
          value: false,
        },
      ],
      thinkingOptionId: null,
      effectiveThinkingOptionId: null,
      createdAt: "2026-04-03T12:00:00.000Z",
      updatedAt: "2026-04-03T12:00:00.000Z",
      lastUserMessageAt: null,
      status: "idle",
      capabilities: {
        supportsStreaming: true,
        supportsSessionPersistence: true,
        supportsDynamicModes: true,
        supportsMcpServers: true,
        supportsReasoningStream: true,
        supportsToolInvocations: true,
        supportsRewindConversation: false,
        supportsRewindFiles: false,
        supportsRewindBoth: false,
      },
      currentModeId: null,
      availableModes: [],
      pendingPermissions: [],
      persistence: null,
      title: null,
      labels: {},
    });

    expect(parsed.features).toHaveLength(1);
    expect(parsed.features?.[0]?.id).toBe("fast_mode");
  });

  it("accepts featureless and explicit-empty snapshots while rejecting null features", () => {
    const base = {
      id: "agent-pi-features",
      provider: "pi",
      cwd: "/tmp/project",
      model: null,
      thinkingOptionId: null,
      effectiveThinkingOptionId: null,
      createdAt: "2026-04-03T12:00:00.000Z",
      updatedAt: "2026-04-03T12:00:00.000Z",
      lastUserMessageAt: null,
      status: "idle",
      capabilities: {
        supportsStreaming: true,
        supportsSessionPersistence: true,
        supportsDynamicModes: false,
        supportsMcpServers: true,
        supportsReasoningStream: true,
        supportsToolInvocations: true,
        supportsRewindConversation: false,
        supportsRewindFiles: false,
        supportsRewindBoth: false,
      },
      currentModeId: null,
      availableModes: [],
      pendingPermissions: [],
      persistence: null,
      title: null,
      labels: {},
    };
    const omitted = AgentSnapshotPayloadSchema.parse(base);
    expect(omitted.features).toBeUndefined();
    expect(AgentSnapshotPayloadSchema.parse({ ...base, features: [] }).features).toEqual([]);
    expect(AgentSnapshotPayloadSchema.safeParse({ ...base, features: null }).success).toBe(false);

    const wire = SessionOutboundMessageSchema.parse({
      type: "agent_update",
      payload: { kind: "upsert", agent: base, project: null },
    });
    expect(wire.type).toBe("agent_update");
    if (wire.type === "agent_update" && wire.payload.kind === "upsert") {
      expect(wire.payload.agent.features).toBeUndefined();
    }
  });

  it("accepts featureless provider responses and preserves explicit errors while rejecting null", () => {
    const payload = {
      requestId: "features-pi",
      provider: "pi",
      error: null,
      fetchedAt: "2026-04-03T12:00:00.000Z",
    };
    const omitted = SessionOutboundMessageSchema.parse({
      type: "list_provider_features_response",
      payload,
    });
    if (omitted.type !== "list_provider_features_response") throw new Error("wrong response type");
    expect(omitted.payload.features).toBeUndefined();
    expect(omitted.payload.error).toBeNull();

    const empty = SessionOutboundMessageSchema.parse({
      type: "list_provider_features_response",
      payload: { ...payload, features: [] },
    });
    if (empty.type !== "list_provider_features_response") throw new Error("wrong response type");
    expect(empty.payload.features).toEqual([]);

    const rejected = SessionOutboundMessageSchema.parse({
      type: "list_provider_features_response",
      payload: { ...payload, error: 'provider "pi" option "command" is owned by the host' },
    });
    if (rejected.type !== "list_provider_features_response") throw new Error("wrong response type");
    expect(rejected.payload.error).toBe('provider "pi" option "command" is owned by the host');
    expect(rejected.payload.features).toBeUndefined();

    expect(
      SessionOutboundMessageSchema.safeParse({
        type: "list_provider_features_response",
        payload: { ...payload, features: null },
      }).success,
    ).toBe(false);
  });

  it("accepts optional active turn identity without requiring it from old daemons", () => {
    const base = {
      id: "agent-turn-identity",
      provider: "codex",
      cwd: "/tmp/project",
      model: "gpt-5",
      createdAt: "2026-07-31T12:00:00.000Z",
      updatedAt: "2026-07-31T12:00:01.000Z",
      lastUserMessageAt: "2026-07-31T12:00:00.000Z",
      status: "running",
      capabilities: {
        supportsStreaming: true,
        supportsSessionPersistence: true,
        supportsDynamicModes: true,
        supportsMcpServers: true,
        supportsReasoningStream: true,
        supportsToolInvocations: true,
        supportsRewindConversation: false,
        supportsRewindFiles: false,
        supportsRewindBoth: false,
      },
      currentModeId: null,
      availableModes: [],
      pendingPermissions: [],
      persistence: null,
      title: null,
      labels: {},
    };

    expect(AgentSnapshotPayloadSchema.parse(base).activeTurn).toBeUndefined();
    expect(
      AgentSnapshotPayloadSchema.parse({
        ...base,
        activeTurn: {
          turnId: "turn-1",
          startedAt: "2026-07-31T12:00:00.000Z",
        },
      }).activeTurn,
    ).toEqual({
      turnId: "turn-1",
      startedAt: "2026-07-31T12:00:00.000Z",
    });
  });

  it("defaults missing rewind capabilities to false", () => {
    const parsed = AgentSnapshotPayloadSchema.parse({
      id: "agent-123",
      provider: "codex",
      cwd: "/tmp/project",
      model: "gpt-5",
      thinkingOptionId: null,
      effectiveThinkingOptionId: null,
      createdAt: "2026-04-03T12:00:00.000Z",
      updatedAt: "2026-04-03T12:00:00.000Z",
      lastUserMessageAt: null,
      status: "idle",
      capabilities: {
        supportsStreaming: true,
        supportsSessionPersistence: true,
        supportsDynamicModes: true,
        supportsMcpServers: true,
        supportsReasoningStream: true,
        supportsToolInvocations: true,
        supportsRewindConversation: false,
        supportsRewindFiles: false,
        supportsRewindBoth: false,
      },
      currentModeId: null,
      availableModes: [],
      pendingPermissions: [],
      persistence: null,
      title: null,
      labels: {},
    });

    expect(parsed.capabilities.supportsRewindConversation).toBe(false);
    expect(parsed.capabilities.supportsRewindFiles).toBe(false);
    expect(parsed.capabilities.supportsRewindBoth).toBe(false);
  });
});
