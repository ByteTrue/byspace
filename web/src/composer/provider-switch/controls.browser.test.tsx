import React from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AgentFeature } from "@/protocol/agent-types";
import { ProviderSwitchSchema, type ProviderSwitch } from "@/protocol/messages";
import {
  dispatchComposerAgentMessage,
  queueComposerMessage,
  sendQueuedComposerMessageNow,
  type ComposerSendConnection,
  type QueuedComposerMessage,
  type QueueWriter,
} from "@/composer/actions";
import { ProviderSwitchControls } from "./controls";
import { captureProviderSwitch, useProviderSwitch } from "./store";

interface FeatureResponse {
  error: string | null;
  features: AgentFeature[];
}

const FAST: AgentFeature = { type: "toggle", id: "fast_mode", label: "Fast", value: false };
const host = "switch-host";
const agent = "switch-agent";

const runtime = vi.hoisted(() => ({
  connected: true,
  connection: null as null | { listProviderFeatures: ReturnType<typeof vi.fn> },
  preferences: {
    providerPreferences: {} as Record<string, { featureValues?: Record<string, unknown> }>,
  },
}));

vi.mock("@/runtime/host-runtime", () => ({
  useHostRuntimeConnection: () => runtime.connection,
  useHostRuntimeIsConnected: () => runtime.connected,
}));
vi.mock("@/hooks/use-form-preferences", () => ({
  mergeProviderPreferences: (input: unknown) => input,
  useFormPreferences: () => ({
    preferences: runtime.preferences,
    isLoading: false,
    updatePreferences: vi.fn(async () => runtime.preferences),
  }),
}));
vi.mock("@/composer/agent-controls", async () => {
  const react = await import("react");
  return {
    DraftAgentControls: ({
      features = [],
    }: {
      features?: Array<{ id: string; value?: unknown }>;
    }) =>
      react.createElement(
        "div",
        { "data-testid": "draft-features" },
        features.map((feature) => `${feature.id}:${String(feature.value)}`).join(","),
      ),
  };
});
vi.mock("react-i18next", async (importOriginal) => {
  const actual = await importOriginal<typeof import("react-i18next")>();
  return {
    ...actual,
    useTranslation: () => ({ t: (key: string) => key }),
  };
});

let root: Root | undefined;
let queryClient: QueryClient | undefined;

function mount(draft: ProviderSwitch) {
  const container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  flushSync(() =>
    root?.render(
      <QueryClientProvider client={queryClient!}>
        <ProviderSwitchControls
          serverId={host}
          agentId={agent}
          cwd="/repo"
          draft={draft}
          disabled={false}
        />
      </QueryClientProvider>,
    ),
  );
}

function featureText() {
  return document.querySelector('[data-testid="draft-features"]')?.textContent ?? "";
}

beforeEach(() => {
  useProviderSwitch.getState().stage(host, agent, null);
  runtime.connected = true;
  runtime.connection = null;
  runtime.preferences = {
    providerPreferences: { target: { featureValues: { fast_mode: true } } },
  };
});

afterEach(() => {
  if (root) flushSync(() => root?.unmount());
  root = undefined;
  queryClient?.clear();
  queryClient = undefined;
  document.body.replaceChildren();
  useProviderSwitch.getState().stage(host, agent, null);
  sessionStorage.clear();
});

describe("ProviderSwitchControls feature defaults", () => {
  it("stages fetched defaults so a queued send carries them", async () => {
    let resolveFeatures!: (response: FeatureResponse) => void;
    const pending = new Promise<FeatureResponse>((resolve) => {
      resolveFeatures = resolve;
    });
    const listProviderFeatures = vi.fn(() => pending);
    runtime.connection = { listProviderFeatures };
    const staged = ProviderSwitchSchema.parse({ provider: "target", model: "alt" });
    useProviderSwitch.getState().stage(host, agent, staged);
    mount(staged);

    await expect.poll(() => listProviderFeatures.mock.calls.length).toBe(1);
    expect(captureProviderSwitch(host, agent)?.featureValues).toBeUndefined();

    resolveFeatures({ error: null, features: [FAST] });
    await expect.poll(featureText).toBe("fast_mode:true");
    await expect
      .poll(() => captureProviderSwitch(host, agent)?.featureValues)
      .toEqual({
        fast_mode: true,
      });

    const captured = captureProviderSwitch(host, agent);
    expect(captured).toMatchObject({ provider: "target", model: "alt" });
    expect(captured?.featureValues).toEqual({ fast_mode: true });

    let queueMap = new Map<string, QueuedComposerMessage[]>();
    const queue: QueueWriter = {
      read: (id) => queueMap.get(id) ?? [],
      write: (updater) => {
        queueMap = updater(queueMap);
      },
    };
    const queued = queueComposerMessage({
      agentId: agent,
      providerSwitch: captured,
      text: "continue",
      attachments: [],
      queue,
    });
    expect(queued.queued?.providerSwitch).toEqual(captured);

    const sent: Array<{
      agentId: string;
      text: string;
      options: Parameters<ComposerSendConnection["agent"]["sendAgentMessage"]>[2];
    }> = [];
    const connection: ComposerSendConnection = {
      agent: {
        async sendAgentMessage(agentId, text, options) {
          sent.push({ agentId, text, options });
        },
      },
      workspaceGit: {
        async uploadFile() {
          throw new Error("unexpected upload");
        },
      },
    };
    const result = await sendQueuedComposerMessageNow({
      agentId: agent,
      messageId: queued.queued!.id,
      queue,
      submitMessage: async ({ text, attachments, providerSwitch }) => {
        await dispatchComposerAgentMessage({
          connection,
          agentId: agent,
          text,
          attachments,
          providerSwitch,
          encodeImages: async () => [],
          submission: {
            begin: () => {},
            accept: () => {},
            reject: () => "rejected",
          },
        });
      },
    });

    expect(result).toEqual({ status: "submitted" });
    expect(sent).toHaveLength(1);
    expect(sent[0]?.options.providerSwitch).toEqual(captured);
    expect(sent[0]?.options.providerSwitch?.featureValues).toEqual({ fast_mode: true });
  });

  it("does not overwrite explicit user feature values when fetched defaults arrive", async () => {
    const pending = Promise.resolve({ error: null, features: [FAST] });
    const listProviderFeatures = vi.fn(() => pending);
    runtime.connection = { listProviderFeatures };
    const explicit = ProviderSwitchSchema.parse({
      provider: "target",
      model: "alt",
      featureValues: { fast_mode: false },
    });
    useProviderSwitch.getState().stage(host, agent, explicit);
    mount(explicit);

    await expect.poll(() => listProviderFeatures.mock.calls.length).toBe(1);
    await expect.poll(featureText).toBe("fast_mode:false");
    const captured: ProviderSwitch | undefined = captureProviderSwitch(host, agent);
    expect(captured).toBe(explicit);
    expect(captured?.featureValues).toEqual({ fast_mode: false });
  });
});
