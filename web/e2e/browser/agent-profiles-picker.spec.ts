import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import { seedWorkspace } from "../support/helpers/seed-connection";
import {
  expectWorkspaceAgentConfiguration,
  submitDraftAgent,
  waitForDraftComposer,
} from "../support/helpers/command-center-agent-controls";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import { expect, test } from "../support/fixtures";
import {
  applyProfileFromPicker,
  closeModelPicker,
  expectComposerDoesNotName,
  expectAgentProfilesEmptyPrompt,
  expectProfileEditTooltip,
  expectComposerMode,
  expectComposerModel,
  expectModelRowSelected,
  expectProfileEditIsPencilOnly,
  expectProfileVisibleForProvider,
  openModelPicker,
  openAgentProfilesFromEmptyPrompt,
  seedAgentProfiles,
} from "../support/helpers/agent-profiles";
import { expectComposerVisible } from "../support/helpers/composer";
import { openAgentRoute, seedMockAgentWorkspace } from "../support/helpers/mock-agent";

const PROFILE = {
  id: "agent_profile_e2e_ui_work",
  name: "UI work",
  icon: "🎨",
  provider: "mock",
  model: "one-minute-stream",
  modeId: "approval-test",
  notes: "Use for UI work.",
};

const PROFILE_SUMMARY = "Mock Load Test · One minute stream · Approval test";

test.describe("Agent profiles in the model picker", () => {
  test("an empty host still exposes agent profile settings from the picker", async ({ page }) => {
    const seed = await seedAgentProfiles([]);
    const workspace = await seedMockAgentWorkspace({
      repoPrefix: "agent-profiles-empty-",
      title: "Agent profiles empty",
    });

    try {
      await openAgentRoute(page, workspace);
      await expectComposerVisible(page);
      await openModelPicker(page);
      await expectAgentProfilesEmptyPrompt(page);
      await openAgentProfilesFromEmptyPrompt(page);
    } finally {
      await workspace.cleanup();
      await seed.restore();
    }
  });

  test("applying a pinned profile materializes it into the composer and is then forgotten", async ({
    page,
  }) => {
    const seed = await seedAgentProfiles([PROFILE]);
    // A live agent is one provider's process, so the profile has to name that
    // same provider or the picker will not offer it at all.
    const workspace = await seedMockAgentWorkspace({
      repoPrefix: "agent-profiles-picker-",
      title: "Agent profiles picker",
      model: "ten-second-stream",
      modeId: "load-test",
    });

    try {
      await test.step("the agent starts on its seeded model and mode", async () => {
        await openAgentRoute(page, workspace);
        await expectComposerVisible(page);
        await expectComposerModel(page, "Ten second stream");
        await expectComposerMode(page, "Load test");
      });

      await test.step("the sole provider opens directly", async () => {
        await openModelPicker(page);
        await expect(page.getByTestId("model-search-input").first()).toBeVisible();
        await expect(page.getByTestId("sheet-header-back")).toHaveCount(0);
        await expect(page.locator('[data-testid^="model-provider-"]')).toHaveCount(0);
        await expectProfileVisibleForProvider(page, {
          name: PROFILE.name,
          summary: PROFILE_SUMMARY,
        });
        await expectProfileEditIsPencilOnly(page);
        await expectProfileEditTooltip(page);
      });

      await test.step("applying it writes its model and mode into the composer", async () => {
        await applyProfileFromPicker(page, PROFILE.name);
        await expect(
          page.getByRole("alert").filter({ hasText: "Profile applied to agent" }),
        ).toBeVisible();
        await expectComposerModel(page, "One minute stream");
        await expectComposerMode(page, "Approval test");
        await expectWorkspaceAgentConfiguration(workspace, {
          id: workspace.agentId,
          provider: "mock",
          model: "one-minute-stream",
          modeId: "approval-test",
        });
      });

      await test.step("the composer names the model, never the profile", async () => {
        await expectComposerDoesNotName(page, PROFILE.name);
      });

      await test.step("reopening returns directly to the provider models", async () => {
        await openModelPicker(page);
        await expect(page.getByTestId("model-search-input").first()).toBeVisible();
        await expectProfileVisibleForProvider(page, {
          name: PROFILE.name,
          summary: PROFILE_SUMMARY,
        });
        await expectModelRowSelected(page, { provider: "mock", modelId: "one-minute-stream" });
        await closeModelPicker(page);
      });
    } finally {
      await workspace.cleanup();
      await seed.restore();
    }
  });
});

test("a removed model is announced without sending live Apply", async ({ page }) => {
  const seed = await seedAgentProfiles([{ ...PROFILE, model: "gone-model" }]);
  const workspace = await seedMockAgentWorkspace({
    repoPrefix: "profile-invalid-",
    title: "Invalid model",
    model: "ten-second-stream",
    modeId: "load-test",
  });
  const applies: string[] = [];
  page.on("websocket", (socket) =>
    socket.on("framesent", ({ payload }) => {
      if (payload.toString().includes("agent.config.apply.request"))
        applies.push(payload.toString());
    }),
  );
  try {
    await openAgentRoute(page, workspace);
    await expectComposerModel(page, "Ten second stream");
    await openModelPicker(page);
    await applyProfileFromPicker(page, PROFILE.name);
    await expect(
      page.getByText("Profile unavailable. Check the model and options, then try again."),
    ).toBeVisible();
    expect(applies).toHaveLength(0);
    await expectComposerModel(page, "Ten second stream");
  } finally {
    await workspace.cleanup();
    await seed.restore();
  }
});

test("partial rejection restores the accepted model without remembering rejected thinking", async ({
  page,
}) => {
  const profile = LAUNCH_PROFILE;
  const seed = await seedAgentProfiles([profile]);
  const workspace = await seedMockAgentWorkspace({
    repoPrefix: "profile-partial-",
    title: "Partial",
    model: "one-minute-stream",
    modeId: "load-test",
  });
  const applies: unknown[] = [];
  let rejected = false;
  let refreshes = 0;
  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((raw) => {
      const envelope = JSON.parse(raw.toString());
      const request = envelope.message;
      if (request?.type === "agent.config.apply.request") {
        applies.push(request);
        server.send(
          JSON.stringify({
            ...envelope,
            message: { ...request, config: { modelId: request.config.modelId } },
          }),
        );
        return;
      }
      if (rejected && request?.type === "agent.get.request") refreshes++;
      server.send(raw);
    });
    server.onMessage((raw) => {
      const envelope = JSON.parse(raw.toString());
      const reply = envelope.message;
      if (applies.length && reply?.type === "agent_update") return;
      if (reply?.type === "agent.config.apply.response" && reply.payload.accepted) {
        rejected = true;
        reply.payload.accepted = false;
        reply.payload.error = "Thinking refused";
        ws.send(JSON.stringify(envelope));
        return;
      }
      ws.send(raw);
    });
  });
  try {
    await openAgentRoute(page, workspace);
    await expectComposerModel(page, "One minute stream");
    await openModelPicker(page);
    await applyProfileFromPicker(page, profile.name);
    await expect(page.getByRole("alert").filter({ hasText: "Thinking refused" })).toBeVisible();
    expect(applies).toEqual([
      expect.objectContaining({
        agentId: workspace.agentId,
        expectedProvider: "mock",
        config: { modelId: profile.model, thinkingOptionId: "high", modeId: "approval-test" },
      }),
    ]);
    const preferences = await page.evaluate(() =>
      localStorage.getItem("@byspace:create-agent-preferences"),
    );
    expect(preferences ?? "").not.toContain('"high"');
    await expect.poll(() => refreshes).toBeGreaterThan(0);
    await expectComposerModel(page, "Ten second stream");
    await expectComposerMode(page, "Load test");
  } finally {
    await workspace.cleanup();
    await seed.restore();
  }
});

test("live Apply rechecks the Workspace, Provider and capabilities and requires explicit retry", async ({
  page,
}) => {
  test.setTimeout(90000);
  const seed = await seedAgentProfiles([PROFILE]);
  const workspace = await seedMockAgentWorkspace({
    repoPrefix: "profile-guard-",
    title: "Guard",
    model: "ten-second-stream",
    modeId: "load-test",
  });
  let scenario = "";
  let applies = 0;
  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((raw) => {
      if (JSON.parse(raw.toString()).message?.type === "agent.config.apply.request") applies++;
      server.send(raw);
    });
    server.onMessage((raw) => {
      const envelope = JSON.parse(raw.toString());
      const reply = envelope.message;
      if (scenario && reply?.type === "agent.get.response" && reply.payload.agent) {
        const agent = reply.payload.agent;
        if (scenario === "workspace") agent.workspaceId = "other-workspace";
        if (scenario === "provider") agent.provider = "claude";
        if (scenario === "loading") agent.capabilities.canSelectModel = false;
        if (scenario === "revoked") reply.payload.agent = null;
        ws.send(JSON.stringify(envelope));
        return;
      }
      ws.send(raw);
    });
  });
  try {
    await openAgentRoute(page, workspace);
    await expectComposerModel(page, "Ten second stream");
    for (const state of ["workspace", "provider", "revoked", "loading"]) {
      scenario = state;
      await openModelPicker(page);
      await applyProfileFromPicker(page, PROFILE.name);
      const alert = page.getByRole("alert").filter({ hasText: "Profile unavailable" });
      await expect(alert).toBeVisible();
      await alert.getByRole("button", { name: "Close" }).click();
      await expect(alert).toBeHidden();
      expect(applies).toBe(0);
    }
    scenario = "";
    await openModelPicker(page);
    await applyProfileFromPicker(page, PROFILE.name);
    await expectComposerModel(page, "One minute stream");
    expect(applies).toBe(1);
  } finally {
    await workspace.cleanup();
    await seed.restore();
  }
});

const LAUNCH_PROFILE = {
  ...PROFILE,
  model: "ten-second-stream",
  thinkingOptionId: "high",
  systemPrompt: "Launch only",
};

test("the same draft profile carries its creation-only prompt exactly once", async ({ page }) => {
  const seed = await seedAgentProfiles([LAUNCH_PROFILE]);
  const workspace = await seedWorkspace({ repoPrefix: "profile-prompt-" });
  const creates: unknown[] = [];
  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((raw) => {
      const message = JSON.parse(raw.toString()).message;
      if (message?.type === "agent.create.request") {
        creates.push(message);
      }
      server.send(raw);
    });
    server.onMessage((raw) => ws.send(raw));
  });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await openModelPicker(page);
    await applyProfileFromPicker(page, LAUNCH_PROFILE.name);
    await expect(
      page.getByRole("alert").filter({ hasText: "Profile applied to draft" }),
    ).toBeVisible();
    await submitDraftAgent(page, "Create with the selected settings");
    await expect.poll(() => creates.length).toBe(1);
    expect(creates[0]).toMatchObject({
      config: {
        provider: "mock",
        model: LAUNCH_PROFILE.model,
        modeId: LAUNCH_PROFILE.modeId,
        thinkingOptionId: "high",
        systemPrompt: "Launch only",
      },
    });
    expect(JSON.stringify(creates).match(/Launch only/g)).toHaveLength(1);
    expect(JSON.stringify(creates)).not.toContain(LAUNCH_PROFILE.id);
  } finally {
    await workspace.cleanup();
    await seed.restore();
  }
});

test("live Apply omits removed and launch-only options, heals missing modes and never invents a model", async ({
  page,
}) => {
  const seed = await seedAgentProfiles([
    {
      ...PROFILE,
      id: "removed-options",
      name: "Removed options",
      model: "",
      modeId: "removed",
      featureValues: { opaque: "legacy" },
    },
    {
      ...PROFILE,
      id: "removed-thinking",
      name: "Removed thinking",
      thinkingOptionId: "unsupported",
    },
    {
      ...PROFILE,
      id: "mode-only",
      name: "Mode only",
      model: "",
      featureValues: { launch_only: true },
    },
  ]);
  const workspace = await seedMockAgentWorkspace({
    repoPrefix: "profile-mode-",
    title: "Mode only",
    model: "ten-second-stream",
    modeId: "load-test",
  });
  const configs: unknown[] = [];
  page.on("websocket", (socket) =>
    socket.on("framesent", ({ payload }) => {
      const raw = payload.toString();
      if (raw.includes("agent.config.apply.request")) configs.push(JSON.parse(raw).message.config);
    }),
  );
  try {
    await openAgentRoute(page, workspace);
    await expectComposerModel(page, "Ten second stream");
    for (const name of ["Removed options", "Removed thinking"]) {
      await openModelPicker(page);
      await applyProfileFromPicker(page, name);
      const alert = page.getByRole("alert").filter({ hasText: "Profile unavailable" });
      await expect(alert).toBeVisible();
      await alert.getByRole("button", { name: "Close" }).click();
      await expect(alert).toBeHidden();
      expect(configs).toHaveLength(0);
    }
    await openModelPicker(page);
    await applyProfileFromPicker(page, "Mode only");
    await expectComposerMode(page, "Approval test");
    await expectComposerModel(page, "Ten second stream");
    expect(configs).toEqual([{ modeId: "approval-test" }]);
    await expect(
      page.getByRole("alert").filter({ hasText: "Some profile options were unavailable" }),
    ).toBeVisible();
  } finally {
    await workspace.cleanup();
    await seed.restore();
  }
});

test("a delayed Apply acknowledgement cannot remember a superseded mode", async ({ page }) => {
  const gate = await installDaemonWebSocketGate(page);
  const seed = await seedAgentProfiles([PROFILE]);
  const workspace = await seedMockAgentWorkspace({
    repoPrefix: "profile-late-",
    title: "Late acknowledgement",
  });
  try {
    await openAgentRoute(page, workspace);
    await expectComposerMode(page, "Load test");
    gate.holdNextServerMessage("agent.config.apply.response");
    await openModelPicker(page);
    await applyProfileFromPicker(page, PROFILE.name);
    await gate.waitForHeldServerMessage("agent.config.apply.response");
    await expectComposerMode(page, "Approval test");
    await workspace.connection.agent.setAgentMode(workspace.agentId, "load-test");
    await expectComposerMode(page, "Load test");
    gate.releaseHeldServerMessage("agent.config.apply.response");
    await expect(page.getByRole("alert").filter({ hasText: "Profile unavailable" })).toBeVisible();
    await expectComposerMode(page, "Load test");
    const saved = await page.evaluate(() =>
      localStorage.getItem("@byspace:create-agent-preferences"),
    );
    expect(saved ?? "").not.toContain("approval-test");
    expect(gate.getConnectionRequestCount("agent.config.apply.request")).toBe(1);
  } finally {
    await workspace.cleanup();
    await seed.restore();
  }
});

test("a disconnect during the Agent read never replays Apply on reconnect", async ({ page }) => {
  const gate = await installDaemonWebSocketGate(page);
  const seed = await seedAgentProfiles([PROFILE]);
  const workspace = await seedMockAgentWorkspace({
    repoPrefix: "profile-disconnect-",
    title: "Disconnect",
  });
  try {
    await openAgentRoute(page, workspace);
    await expectComposerMode(page, "Load test");
    await openModelPicker(page);
    gate.holdNextServerMessage("agent.get.response");
    await applyProfileFromPicker(page, PROFILE.name);
    await gate.waitForHeldServerMessage("agent.get.response");
    await expect(page.getByRole("alert").filter({ hasText: "Applying profile" })).toBeVisible();
    const reads = gate.getConnectionRequestCount("agent.get.request");
    await openModelPicker(page);
    await applyProfileFromPicker(page, PROFILE.name);
    expect(gate.getConnectionRequestCount("agent.get.request")).toBe(reads);
    const starts = gate.getDirectoryRequestStartCounts().total.agents;
    await gate.drop();
    await gate.waitForBlockedConnection();
    gate.restore();
    await expect
      .poll(() => gate.getDirectoryRequestStartCounts().total.agents, { timeout: 30000 })
      .toBeGreaterThan(starts);
    await expectComposerMode(page, "Load test");
    await openModelPicker(page);
    expect(gate.getConnectionRequestCount("agent.config.apply.request")).toBe(0);
    await applyProfileFromPicker(page, PROFILE.name);
    await expectComposerModel(page, "One minute stream");
    expect(gate.getConnectionRequestCount("agent.config.apply.request")).toBe(1);
  } finally {
    gate.restore();
    await workspace.cleanup();
    await seed.restore();
  }
});

test("applying a model leaves a pending action unanswered", async ({ page }) => {
  const gate = await installDaemonWebSocketGate(page);
  const seed = await seedAgentProfiles([{ ...PROFILE, modeId: "" }]);
  const workspace = await seedMockAgentWorkspace({
    repoPrefix: "profile-pending-",
    title: "Pending",
    initialPrompt: "Emit synthetic plan approval.",
  });
  try {
    await openAgentRoute(page, workspace);
    const pending = page.getByTestId("permission-plan-card");
    await expect(pending).toBeVisible();
    await openModelPicker(page);
    await applyProfileFromPicker(page, PROFILE.name);
    await expectComposerModel(page, "One minute stream");
    await expect(pending).toBeVisible();
    expect(gate.getConnectionRequestCount("agent.permission.respond.request")).toBe(0);
  } finally {
    await workspace.cleanup();
    await seed.restore();
  }
});
