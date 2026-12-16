"""Replay the Chief Pi test inputs against an unmodified nanobot checkout.

uv run --no-project --with-requirements <nanobot>/pyproject.toml --with pytest \
    python -B internal/server/testdata/chief_subagent_reference.py <nanobot>
"""
import gc
import asyncio
import json
import os
from pathlib import Path
import sys
import subprocess
import tempfile

repo = Path(sys.argv[1]).resolve()
assert subprocess.check_output(["git", "-C", repo, "rev-parse", "HEAD"], text=True).strip() == "bb7ea5f40c3749ee7588c6ded6ac6a7ee70b8ed4"
sys.path[:0] = [str(repo), str(repo / "tests")]
root = tempfile.TemporaryDirectory()
for key in ("HOME", "USERPROFILE", "NANOBOT_HOME"):
    os.environ[key] = root.name

from agent.test_subagent_sessions import (
    LLMResponse, MessageBus, RequestContext, ToolCallRequest, _ScriptedProvider,
    make_agent_loop, request_context, stop_loop,
)
from loguru import logger

logger.remove()


async def check(case):
    started = asyncio.Event()
    notice = asyncio.Queue()

    async def reply(call):
        text = str(call["messages"][-1]["content"])
        if "[Subagent" in text:
            notice.put_nowait(text)
            return LLMResponse(content="Parent saw wakeup.")
        started.set()
        if case in ("cancelled", "interrupted"):
            await asyncio.Event().wait()
        if case == "length":
            return LLMResponse(content="Partial", finish_reason="length")
        if case == "incomplete":
            return LLMResponse(content="Partial", tool_calls=[ToolCallRequest(
                id="call_read", name="read_file", arguments={"path": "fact.txt"},
            )])
        return LLMResponse(content="Facts collected: 42.")

    path = Path(root.name) / case
    path.mkdir()
    (path / "fact.txt").write_text("42")
    loop = make_agent_loop(workspace=path, bus=MessageBus(), provider=_ScriptedProvider(reply),
                           max_tool_iterations=1)
    parent = "websocket:parent-1"
    header = await loop.sessions.state.get_header(parent)
    worker = asyncio.create_task(loop.run())
    try:
        await loop.subagents.create("Collect facts", parent_key=parent,
                                    parent_generation="obsolete" if case == "stale" else header.generation, origin_message_id="msg-1")
        await started.wait()
        task, = await loop.subagents.alist_for_parent(parent)
        if case == "cancelled":
            cancelled = await loop.subagents.cancel(task["task_id"], parent)
            assert cancelled["state"] == "cancelled" and notice.empty()
            print(case, cancelled["state"], "direct result")
            return
        if case == "interrupted":
            # Read the same persisted workspace as a newly started gateway, before graceful close.
            reopened = make_agent_loop(workspace=path, bus=MessageBus(), provider=_ScriptedProvider(reply))
            await reopened.subagents.recover_interrupted()
            record = await reopened.subagents.aget(task["task_id"], parent)
            print(case, record["state"])
            assert record["state"] == "interrupted"
            return
        if case == "stale":
            while loop.subagents.has_pending_work:
                await asyncio.sleep(0.01)
            assert (await loop.subagents.aget(task["task_id"], parent))["state"] == "done"
            assert notice.empty()
            print(case, "no wakeup")
            return
        event = await notice.get()
        with request_context(RequestContext(channel="websocket", chat_id="parent-1", session_key=parent)):
            out = json.loads(await loop.tools.get("read_session").execute(session_key=task["session_key"]))
        print(case, out["task_state"], event[-450:])
        assert task["session_key"] in event and "not user input" in event
        assert out["task_state"] == ("incomplete" if case == "length" else case)
        if case == "done":
            assert "Facts collected: 42." in str(out["messages"])
    finally:
        await stop_loop(loop, worker, timeout=5)


async def main():
    for case in ("done", "cancelled", "incomplete", "interrupted", "stale", "length"):
        await asyncio.wait_for(check(case), 10)


asyncio.run(main())
gc.collect()
root.cleanup()
