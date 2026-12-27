import { describe, expect, it } from "vitest";
import { ServerInfoStatusPayloadSchema } from "./server-info.js";
import {
  AgentSkillsSaveSelectionRequestSchema,
  MutableDaemonConfigSchema,
  SessionInboundMessageSchema,
  SessionOutboundMessageSchema,
} from "./messages.js";

describe("agent skills protocol", () => {
  it("parses dotted selection requests and confirmation", () => {
    expect(
      AgentSkillsSaveSelectionRequestSchema.parse({
        type: "agent.skills.save_selection.request",
        requestId: "request-1",
        selection: { mode: "custom", skills: ["byspace"] },
        targets: ["agents"],
        confirmedRemovals: ["byspace-loop"],
      }),
    ).toMatchObject({ requestId: "request-1" });
    expect(
      SessionInboundMessageSchema.safeParse({
        type: "agent.skills.get_status.request",
        requestId: "request-2",
      }).success,
    ).toBe(true);
  });

  it("parses status responses and keeps the capability optional", () => {
    expect(
      SessionOutboundMessageSchema.safeParse({
        type: "agent.skills.get_status.response",
        payload: {
          requestId: "request-3",
          state: "not-installed",
          ops: [{ kind: "add", name: "byspace" }],
          available: ["byspace"],
          installed: [],
          selection: { mode: "all" },
          selectionSaved: false,
          targets: { available: ["agents", "claude"], selected: ["agents"] },
        },
      }).success,
    ).toBe(true);
    expect(
      "skillManagement" in
        (ServerInfoStatusPayloadSchema.parse({
          status: "server_info",
          serverId: "old-daemon",
          features: {},
        }).features ?? {}),
    ).toBe(false);
  });

  it("requires selectionSaved on status responses", () => {
    const status = {
      type: "agent.skills.get_status.response",
      payload: {
        requestId: "request-4",
        state: "not-installed",
        ops: [],
        available: ["byspace"],
        installed: [],
        selection: { mode: "custom", skills: ["byspace"] },
        selectionSaved: false,
        targets: { available: ["agents", "claude"], selected: ["agents"] },
      },
    };

    expect(SessionOutboundMessageSchema.parse(status).payload).toMatchObject({
      selectionSaved: false,
    });
    const withoutField = { ...status, payload: { ...status.payload } };
    delete (withoutField.payload as { selectionSaved?: boolean }).selectionSaved;
    expect(SessionOutboundMessageSchema.safeParse(withoutField).success).toBe(false);
  });

  it("requires install targets on selection requests", () => {
    expect(
      AgentSkillsSaveSelectionRequestSchema.parse({
        type: "agent.skills.save_selection.request",
        requestId: "request-5",
        selection: { mode: "all" },
        targets: ["agents"],
      }),
    ).toMatchObject({ targets: ["agents"] });
    expect(
      AgentSkillsSaveSelectionRequestSchema.safeParse({
        type: "agent.skills.save_selection.request",
        requestId: "request-6",
        selection: { mode: "all" },
      }).success,
    ).toBe(false);
  });

  it("follows the active-turn behavior when a save_selection response arrives", () => {
    const parsed = SessionOutboundMessageSchema.parse({
      type: "agent.skills.save_selection.response",
      payload: {
        requestId: "request-7",
        state: "up-to-date",
        ops: [],
        available: ["byspace"],
        installed: ["byspace"],
        selection: { mode: "all" },
        selectionSaved: true,
        targets: { available: ["agents", "claude"], selected: ["claude"] },
        confirmationRequired: null,
      },
    });

    expect(parsed.type).toBe("agent.skills.save_selection.response");
    expect("payload" in parsed).toBe(true);
  });

  it("keeps install targets separate from the skill selection", () => {
    expect(Object.keys(MutableDaemonConfigSchema.shape)).toContain("skillTargets");
    const skillsShape = MutableDaemonConfigSchema.shape.skills;
    expect(Object.keys(skillsShape.unwrap().shape)).toEqual(["selection"]);
  });

  it("requires install targets on status responses", () => {
    const status = {
      type: "agent.skills.get_status.response",
      payload: {
        requestId: "request-8",
        state: "not-installed",
        ops: [],
        available: ["byspace"],
        installed: [],
        selection: { mode: "all" },
        selectionSaved: true,
      },
    };

    expect(SessionOutboundMessageSchema.safeParse(status).success).toBe(false);
    const withTargets = {
      ...status,
      payload: {
        ...status.payload,
        targets: { available: ["agents", "claude"], selected: ["claude"] },
      },
    };
    const parsedWithTargets = SessionOutboundMessageSchema.parse(withTargets);
    if (parsedWithTargets.type !== "agent.skills.get_status.response") {
      throw new Error("expected agent.skills.get_status.response");
    }
    expect(parsedWithTargets.payload.targets.selected).toEqual(["claude"]);
  });
});
