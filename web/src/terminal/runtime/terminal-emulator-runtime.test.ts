import { describe, expect, it, vi } from "vitest";
import type { TerminalInputModeState } from "@/protocol/terminal-input-mode";
import {
  createTerminalLinkHandler,
  createTerminalResizeEvent,
  encodeTerminalOutput,
} from "./terminal-emulator-runtime";
import { TerminalOutputPipeline, type TerminalOutputSurface } from "./terminal-output-pipeline";

class StubTerminalSurface implements TerminalOutputSurface {
  cols = 0;
  rows = 0;
  resetCalls = 0;
  readonly writeTexts: string[] = [];
  readonly writeCallbacks: Array<() => void> = [];

  write(data: Uint8Array, callback?: () => void): void {
    const text = decodeTerminalOutput(data);
    // The pipeline submits a zero-length sentinel write to gate barrier ops behind the
    // drained write run. Keep its callback (the gate resolves through it) but exclude the
    // empty payload from writeTexts so assertions read like real terminal output.
    if (text.length > 0) {
      this.writeTexts.push(text);
    }
    if (callback) {
      this.writeCallbacks.push(callback);
    }
  }

  reset(): void {
    this.resetCalls += 1;
  }

  resize(cols: number, rows: number): void {
    this.cols = cols;
    this.rows = rows;
  }
}

function createPipeline(): {
  pipeline: TerminalOutputPipeline;
  surface: StubTerminalSurface;
  inputModeChanges: TerminalInputModeState[];
} {
  const surface = new StubTerminalSurface();
  const inputModeChanges: TerminalInputModeState[] = [];
  const pipeline = new TerminalOutputPipeline({
    onInputModeChange: (state) => {
      inputModeChanges.push(state);
    },
  });
  pipeline.attach(surface);
  return { pipeline, surface, inputModeChanges };
}

function terminalOutput(text: string): Uint8Array {
  return encodeTerminalOutput(text);
}

function decodeTerminalOutput(data: string | Uint8Array): string {
  if (typeof data === "string") {
    return data;
  }
  return new TextDecoder().decode(data);
}

describe("terminal output pipeline", () => {
  it("drains contiguous plain writes without waiting for each commit, gating a clear behind them", () => {
    const { pipeline, surface } = createPipeline();
    const committed: string[] = [];

    pipeline.write({
      data: terminalOutput("first"),
      onCommitted: () => {
        committed.push("first");
      },
    });
    pipeline.write({
      data: terminalOutput("second"),
      onCommitted: () => {
        committed.push("second");
      },
    });
    pipeline.clear({
      onCommitted: () => {
        committed.push("clear");
      },
    });
    pipeline.write({
      data: terminalOutput("third"),
      onCommitted: () => {
        committed.push("third");
      },
    });

    // Both plain writes are submitted back-to-back; neither waited on the other's callback.
    // The clear and the write after it stay queued behind the barrier gate (sentinel write).
    expect(surface.writeTexts).toEqual(["first", "second"]);
    expect(surface.resetCalls).toBe(0);
    expect(committed).toEqual([]);

    // writeCallbacks: [0]=first, [1]=second, [2]=barrier-gate sentinel.
    surface.writeCallbacks[0]?.();
    surface.writeCallbacks[1]?.();
    expect(committed).toEqual(["first", "second"]);
    expect(surface.resetCalls).toBe(0);

    // Resolving the sentinel releases the clear, which resets and then drains "third".
    surface.writeCallbacks[2]?.();
    expect(committed).toEqual(["first", "second", "clear"]);
    expect(surface.resetCalls).toBe(1);
    expect(surface.writeTexts).toEqual(["first", "second", "third"]);

    // "third" still commits through its own write callback.
    surface.writeCallbacks[3]?.();
    expect(committed).toEqual(["first", "second", "clear", "third"]);
  });

  it("falls back to timeout commit for a barrier op when the gate sentinel never fires", () => {
    vi.useFakeTimers();
    const { pipeline, surface } = createPipeline();
    const onCommitted = vi.fn();

    // restoreOutput is a barrier; if xterm never commits the gate sentinel, the barrier still
    // applies (and commits) after the 5s safety timeout instead of stalling forever.
    pipeline.restoreOutput({
      data: terminalOutput("stuck"),
      onCommitted,
    });

    expect(onCommitted).not.toHaveBeenCalled();
    expect(surface.resetCalls).toBe(0);
    vi.advanceTimersByTime(5_000);
    // The barrier now runs (write submitted) but its own commit still waits on xterm; advance
    // again to fire the barrier's own write timeout.
    vi.advanceTimersByTime(5_000);
    expect(onCommitted).toHaveBeenCalledTimes(1);
    vi.useRealTimers();
  });

  it("reports input mode changes from terminal output and resets them on snapshots", () => {
    const { surface } = createPipeline();
    const changes: Array<{
      kittyKeyboardFlags: number;
      win32InputMode: boolean;
      bracketedPaste: boolean;
    }> = [];
    const pipeline = new TerminalOutputPipeline({
      onInputModeChange: (state) => {
        changes.push({
          kittyKeyboardFlags: state.kittyKeyboardFlags,
          win32InputMode: state.win32InputMode,
          bracketedPaste: Boolean(state.bracketedPaste),
        });
      },
    });
    pipeline.attach(surface);

    pipeline.write({ data: terminalOutput("\x1b[>7u") });
    pipeline.restoreOutput({ data: terminalOutput("snapshot") });
    // The plain write reports kitty flags synchronously during drain; the snapshot resets
    // them only after its gate sentinel write callback resolves.
    expect(changes).toEqual([
      { kittyKeyboardFlags: 7, win32InputMode: false, bracketedPaste: false },
    ]);

    // The plain write carries no onCommitted, so it registers no callback; writeCallbacks[0]
    // is the barrier gate sentinel.
    surface.writeCallbacks[0]?.();

    expect(changes).toEqual([
      { kittyKeyboardFlags: 7, win32InputMode: false, bracketedPaste: false },
      { kittyKeyboardFlags: 0, win32InputMode: false, bracketedPaste: false },
    ]);
    expect(pipeline.getInputModeState()).toMatchObject({ bracketedPaste: false });
  });

  it("exposes the tracked input mode state", () => {
    const { pipeline } = createPipeline();

    pipeline.write({ data: terminalOutput("\x1b[?2004h") });

    expect(pipeline.getInputModeState()).toMatchObject({
      bracketedPaste: true,
    });
  });

  it("commits each drained plain write through its own surface callback", () => {
    const { pipeline, surface } = createPipeline();
    const committed: string[] = [];

    pipeline.write({
      data: terminalOutput("first"),
      onCommitted: () => {
        committed.push("first");
      },
    });
    pipeline.write({
      data: terminalOutput("second"),
      onCommitted: () => {
        committed.push("second");
      },
    });

    // Both submitted without waiting; each commits independently when its callback fires.
    expect(surface.writeTexts).toEqual(["first", "second"]);
    expect(committed).toEqual([]);

    surface.writeCallbacks[1]?.();
    expect(committed).toEqual(["second"]);

    surface.writeCallbacks[0]?.();
    expect(committed).toEqual(["second", "first"]);
  });

  it("applies a snapshot after the writes ahead of it, never interleaving the reset", () => {
    const { pipeline, surface } = createPipeline();
    const committed: string[] = [];

    pipeline.write({
      data: terminalOutput("before-a"),
      onCommitted: () => {
        committed.push("before-a");
      },
    });
    pipeline.write({
      data: terminalOutput("before-b"),
      onCommitted: () => {
        committed.push("before-b");
      },
    });
    pipeline.restoreOutput({
      data: terminalOutput("snap"),
      onCommitted: () => {
        committed.push("snap");
      },
    });

    // Plain writes are submitted up front; the snapshot's reset+write has not run yet.
    expect(surface.writeTexts).toEqual(["before-a", "before-b"]);

    // writeCallbacks: [0]=before-a, [1]=before-b, [2]=barrier gate sentinel.
    // The snapshot is gated behind the prior writes; resolving the gate runs it after them.
    surface.writeCallbacks[2]?.();
    expect(surface.writeTexts).toEqual(["before-a", "before-b", "\u001bcsnap"]);

    // Snapshot commit fires only after its own write callback, strictly after the writes.
    surface.writeCallbacks[3]?.();
    expect(committed).toEqual(["snap"]);
    expect(surface.resetCalls).toBe(0);
  });

  it("applies a barrier immediately when no writes precede it, suppressing input at once", () => {
    const { pipeline, surface } = createPipeline();

    expect(pipeline.inputSuppressed).toBe(false);

    // No plain writes precede this barrier (mount), so there is nothing to gate: it starts
    // at once with no sentinel, flipping suppressInput synchronously.
    pipeline.restoreOutput({ data: terminalOutput("snapshot") });
    expect(pipeline.inputSuppressed).toBe(true);

    // writeCallbacks[0] is the barrier's own snapshot write; committing it restores input.
    surface.writeCallbacks[0]?.();
    expect(pipeline.inputSuppressed).toBe(false);
  });

  it("gates a barrier behind a preceding plain write before suppressing input", () => {
    const { pipeline, surface } = createPipeline();

    // A plain write is now ungated, so the following barrier must wait on the sentinel.
    pipeline.write({ data: terminalOutput("output") });
    pipeline.restoreOutput({ data: terminalOutput("snapshot") });

    // The plain write carries no onCommitted so it registers no callback; writeCallbacks[0]
    // is the sentinel gate. suppressInput only flips once the gate resolves the barrier.
    expect(pipeline.inputSuppressed).toBe(false);
    surface.writeCallbacks[0]?.();
    expect(pipeline.inputSuppressed).toBe(true);

    // writeCallbacks[1] is the barrier's own snapshot write; committing it restores input.
    surface.writeCallbacks[1]?.();
    expect(pipeline.inputSuppressed).toBe(false);
  });

  it("commits pending output operations during unmount to avoid deadlock", () => {
    const { pipeline } = createPipeline();
    const onCommittedA = vi.fn();
    const onCommittedB = vi.fn();

    pipeline.write({
      data: terminalOutput("a"),
      onCommitted: onCommittedA,
    });
    pipeline.write({
      data: terminalOutput("b"),
      onCommitted: onCommittedB,
    });

    pipeline.flushForUnmount();
    pipeline.detach();

    expect(onCommittedA).toHaveBeenCalledTimes(1);
    expect(onCommittedB).toHaveBeenCalledTimes(1);
  });

  it("clears ungated writes on unmount so remount barriers apply immediately", () => {
    const { pipeline, surface } = createPipeline();

    pipeline.write({ data: terminalOutput("before unmount") });
    pipeline.flushForUnmount();
    pipeline.resetAfterUnmount();
    pipeline.detach();

    const remountedSurface = new StubTerminalSurface();
    pipeline.attach(remountedSurface);
    pipeline.restoreOutput({ data: terminalOutput("restored screen") });

    expect(remountedSurface.writeTexts).toEqual(["\u001bcrestored screen"]);
    expect(remountedSurface.writeCallbacks).toHaveLength(1);
    expect(surface.writeTexts).toEqual(["before unmount"]);
  });

  it("replays snapshots through a single write without first painting a reset terminal", () => {
    const { pipeline, surface } = createPipeline();

    pipeline.restoreOutput({
      data: terminalOutput("hi"),
    });

    // The snapshot is a barrier; its write applies after the gate sentinel (writeCallbacks[0]).
    surface.writeCallbacks[0]?.();

    expect(surface.resetCalls).toBe(0);
    expect(surface.writeTexts).toHaveLength(1);
    expect(surface.writeTexts[0]?.startsWith("\u001bc")).toBe(true);
    expect(surface.writeTexts[0]).toContain("hi");
  });

  it("restores server-rendered ANSI snapshots through the snapshot write path", () => {
    const { pipeline, surface } = createPipeline();

    pipeline.restoreOutput({ data: terminalOutput("restored screen") });

    // restoreOutput is a barrier (suppressInput); it applies after the gate sentinel.
    surface.writeCallbacks[0]?.();

    expect(surface.resetCalls).toBe(0);
    expect(surface.writeTexts).toEqual(["\u001bcrestored screen"]);
  });

  it("marks explicit resize claims as forced so another client can reclaim the same size", () => {
    expect(
      createTerminalResizeEvent({
        rows: 34,
        cols: 181,
        shouldClaim: true,
        forceClaim: true,
      }),
    ).toEqual({
      rows: 34,
      cols: 181,
      shouldClaim: true,
      forceClaim: true,
    });
  });

  it("routes OSC 8 hyperlink activation to onOpenExternalUrl and prevents default", () => {
    const opened: string[] = [];
    const handler = createTerminalLinkHandler((url) => opened.push(url));
    let prevented = false;

    handler.activate(
      {
        preventDefault: () => {
          prevented = true;
        },
      },
      "https://example.com/test",
    );

    expect(prevented).toBe(true);
    expect(opened).toEqual(["https://example.com/test"]);
  });
});

it("restores keyboard modes and stack once before the first live pop", () => {
  const { pipeline, surface } = createPipeline();
  pipeline.restoreOutput({ data: terminalOutput("\x1b[?9001h\x1b[?2004h\x1b[>1u\x1b[>7u") });
  surface.writeCallbacks[0]?.();
  expect(pipeline.getInputModeState()).toMatchObject({
    win32InputMode: true,
    bracketedPaste: true,
    kittyKeyboardFlags: 7,
  });
  pipeline.write({ data: terminalOutput("\x1b[<u") });
  expect(pipeline.getInputModeState().kittyKeyboardFlags).toBe(1);
});

it("does not toggle a retained mode off and back on during catch-up", () => {
  const { pipeline, surface, inputModeChanges } = createPipeline();
  pipeline.write({ data: terminalOutput("\x1b[?2004h") });
  pipeline.restoreOutput({ data: terminalOutput("\x1b[?2004h") });
  surface.writeCallbacks[0]?.();
  expect(inputModeChanges.map((mode) => mode.bracketedPaste)).toEqual([true]);
});
