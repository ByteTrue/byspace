// @vitest-environment jsdom
import { renderHook } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { useAgentAttentionClear } from "./use-agent-attention-clear";

it("clears a completion received before the departing pane can render it", () => {
  const clearAgentAttention = vi.fn(async () => {});
  const { result } = renderHook(() =>
    useAgentAttentionClear({
      agentId: "agent-1",
      connection: { clearAgentAttention },
      readLatestAttention: () => ({ requiresAttention: true, attentionReason: "finished" }),
      isConnected: true,
      requiresAttention: false,
      attentionReason: null,
      isScreenFocused: true,
    }),
  );
  expect(clearAgentAttention).not.toHaveBeenCalled();
  result.current.clearOnAgentBlur();
  expect(clearAgentAttention).toHaveBeenCalledExactlyOnceWith("agent-1");
});
