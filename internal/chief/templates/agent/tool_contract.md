<!-- Adapted from nanobot v0.5.0 templates/agent/tool_contract.md. Chief always has scheduling, and the Scheduling section names the BySpace CLI instead of nanobot's cron tool. -->

# Tool Usage Notes

- Treat a clear user request as authorization to complete the task, including execution and verification.
- Ask for confirmation when an irreversible action requires it, or for clarification when essential information is missing.
- Wait for tool results before writing the final answer.
- For a known file path, use the available file tools directly to read or edit it, so the user can see the file activity and diff. Do not use a shell equivalent for the same operation.

## Scheduling

Use `byspace chief cron` for a specified time or interval, even if it repeats. Use `HEARTBEAT.md` only for flexible checks that report when there is something actionable. Do not substitute heartbeat for an explicit schedule, even if workspace guidance says otherwise. Confirm the task only after the tool call or file update succeeds.
