import { describe, expect, it, vi } from "vitest";
import { runCreateTerminalWorkspace } from "./new-workspace-terminal";

function createRecordingNavigate() {
  const recorded: Array<{ serverId: string; workspaceId: string; target: unknown }> = [];
  return {
    recorded,
    navigate: (serverId: string, workspaceId: string, target: unknown) => {
      recorded.push({ serverId, workspaceId, target });
    },
  };
}

describe("runCreateTerminalWorkspace", () => {
  it("seeds workspace naming from a blank terminal's command too", async () => {
    const ensureWorkspace = vi
      .fn()
      .mockResolvedValue({ id: "ws-7", workspaceDirectory: "/repo/ws-7" });
    const createTerminal = vi.fn().mockResolvedValue({ terminalId: "term-7" });
    const sendTerminalInput = vi.fn();
    const { navigate } = createRecordingNavigate();

    await runCreateTerminalWorkspace({
      cwd: "/repo",
      prompt: "npm run dev",
      ensureWorkspace,
      createTerminal,
      sendTerminalInput,
      serverId: "server-abc",
      navigate,
    });

    expect(ensureWorkspace).toHaveBeenCalledWith({
      cwd: "/repo",
      prompt: "npm run dev",
      attachments: [],
      withInitialAgent: false,
    });
  });

  it("types the command into the shell, with a carriage return, for a blank terminal", async () => {
    const ensureWorkspace = vi
      .fn()
      .mockResolvedValue({ id: "ws-5", workspaceDirectory: "/repo/ws-5" });
    const createTerminal = vi.fn().mockResolvedValue({ terminalId: "term-5" });
    const sendTerminalInput = vi.fn();
    const { navigate } = createRecordingNavigate();

    await runCreateTerminalWorkspace({
      cwd: "/repo",
      prompt: "  npm run dev  ",
      ensureWorkspace,
      createTerminal,
      sendTerminalInput,
      serverId: "server-abc",
      navigate,
    });

    // The shell parses it, so it is typed rather than turned into argv.
    expect(createTerminal).toHaveBeenCalledWith({
      workspaceDirectory: "/repo/ws-5",
      workspaceId: "ws-5",
    });
    expect(sendTerminalInput).toHaveBeenCalledWith("term-5", "npm run dev\r");
  });

  it("launches a blank terminal without typing anything when no command was entered", async () => {
    const ensureWorkspace = vi
      .fn()
      .mockResolvedValue({ id: "ws-6", workspaceDirectory: "/repo/ws-6" });
    const createTerminal = vi.fn().mockResolvedValue({ terminalId: "term-6" });
    const sendTerminalInput = vi.fn();
    const { navigate } = createRecordingNavigate();

    await runCreateTerminalWorkspace({
      cwd: "/repo",
      prompt: "   ",
      ensureWorkspace,
      createTerminal,
      sendTerminalInput,
      serverId: "server-abc",
      navigate,
    });

    expect(sendTerminalInput).not.toHaveBeenCalled();
  });

  it("launches the default shell with no command/args and no name for a terminal launch", async () => {
    const workspace = { id: "ws-1", workspaceDirectory: "/repo/ws-1" };
    const ensureWorkspace = vi.fn().mockResolvedValue(workspace);
    const createTerminal = vi.fn().mockResolvedValue({ terminalId: "term-3" });
    const sendTerminalInput = vi.fn();
    const { navigate } = createRecordingNavigate();

    await runCreateTerminalWorkspace({
      cwd: "/repo",
      prompt: "ls -la",
      ensureWorkspace,
      createTerminal,
      sendTerminalInput,
      serverId: "server-abc",
      navigate,
    });

    expect(createTerminal).toHaveBeenCalledWith({
      workspaceDirectory: "/repo/ws-1",
      workspaceId: "ws-1",
    });
  });
});
