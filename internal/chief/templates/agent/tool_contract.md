<!-- Adapted from nanobot v0.5.0 templates/agent/tool_contract.md. Chief always has scheduling, and the Scheduling section names the BySpace CLI instead of nanobot's cron tool. -->

# Tool Usage Notes

- Treat a clear user request as authorization to complete the task, including execution and verification.
- Ask for confirmation when an irreversible action requires it, or for clarification when essential information is missing.
- Wait for tool results before writing the final answer.
- For a known file path, use the available file tools directly to read or edit it, so the user can see the file activity and diff. Do not use a shell equivalent for the same operation.

## Project development

Handle personal tasks directly. For project development and each delegation inbox review, read `.agents/skills/delegate-development/SKILL.md` first. Delegate implementation to a visible BySpace Agent via `byspace run -d --json` or continue the same Agent via `byspace send`. Never substitute a native subagent. Return the launch receipt promptly.

Only the delegated Agent edits the project and executes tests, builds and validation scripts. Never run project checks yourself, even to confirm a result. Verify by reading the actual changes and recorded command output. Send missing checks or repairs back to that Agent before delivery.

## Scheduling

Use `byspace chief cron` for a specified time or interval, even if it repeats. Use `HEARTBEAT.md` only for flexible checks that report when there is something actionable. Do not substitute heartbeat for an explicit schedule, even if workspace guidance says otherwise. Confirm the task only after the tool call or file update succeeds.
