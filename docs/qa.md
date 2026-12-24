# QA

QA is the main bottleneck of BySpace's product development.

The bar is four questions:

1. Does it work well?
2. Does it regress anything else?
3. Was it tested on every platform it affects?
4. Is there automated coverage, and is that coverage real?

Every pull request needs evidence for the questions its change touches. Pull requests without evidence get closed.

## Evidence

Evidence is something someone else can look at:

- The commands you ran, pasted with their output
- The tests you added and their results
- Before and after screenshots
- A video of the interaction
- Logs, requests, responses

Redact what you need to, keep the technical details. If an agent did the work, submit its raw output. A summary drops the details someone else needs to check it.

Identify the tested revision. Show the triggering action, the result before and after the change, and what happened on failure. For a change spanning clients, check the persisted result and what other connected clients saw. Distinguish jobs that ran from skipped, cancelled and pending jobs. Cross-compiling a Go binary does not exercise platform-specific test files.

Keep hand-made screenshots and recordings under `.dev/`, not in a new root directory — [development.md](development.md#build-outputs) has the layout.

## Does it work well

A feature that works but stutters, shifts the layout, or misaligns by two pixels is not done.

For UI, that means matching the design system in visuals, in interaction, and in performance. [design.md](design.md) is the reference.

The two things that go wrong most often:

- **Layout shift.** Content that jumps as data arrives, a row that resizes when a badge appears, a panel that reflows on first render. Watch the change on a slow connection and on first load, not just after everything is warm.
- **Alignment.** Things align to their glyphs, not to their touch targets. See the alignment rules in [design.md](design.md).

## Does it regress anything else

BySpace is composable by design, which means your change sits next to features you didn't touch. Open the surfaces around it. A change to the agent list affects archive, subagents, and tabs; a change to git actions affects worktrees and the checkout flow.

Performance is part of this. The app is a React web app (`web/`). Verify on a phone-sized viewport: what feels instant on a desktop browser can be visibly slow there.

If your change touches a hot path such as the terminal, the message list, or git polling, submit before and after numbers. [terminal-performance.md](terminal-performance.md) has the terminal pipeline and its benchmarks, and [development.md](development.md) covers renderer and React profiling.

## Every platform it affects

The daemon runs on macOS, Linux, and Windows plus Docker. The client is the web app; verify both a desktop browser and a phone-sized viewport.

You aren't expected to own every device. You are expected to say what you covered:

| Platform | Tested | Notes |
| -------- | ------ | ----- |
| Web      |        |       |

Run `npm run test:e2e:compact --workspace=@bytetrue/web` to check navigation, workspace switching, sending and reconnecting in the phone-sized Playwright project. Pair it with the affected desktop specs. This is browser coverage, not evidence from a physical phone; see [development.md](development.md).

For the rules about which code runs where, read the platform gating section in [CLAUDE.md](../AGENTS.md). The recurring traps have their own docs: [hover.md](hover.md), [menus.md](menus.md), [routing.md](routing.md).

App and daemon ship together from this repo — no version drift. The wire rules for changing both sides at once: [protocol-compatibility.md](protocol-compatibility.md).

## Automated coverage that means something

Tests are evidence only when they exercise the real thing.

- A bug fix needs a regression test that fails on the old code for the reported reason.
- A feature needs tests that go through the same interface a user or a caller uses.
- Web flows need an actual Playwright run, not a mocked-out approximation of one.
- Agent provider work needs manual verification against the real provider by someone who can tell that it worked. A fixture and a mock prove the fixture parses, nothing more.

Tests that mock away the behavior, assert on internals, or pass against the broken code claim coverage that isn't there.

[testing.md](testing.md) is the standard, including how to run suites without freezing your machine. For driving a real daemon in a test, see [ad-hoc-daemon-testing.md](ad-hoc-daemon-testing.md).
