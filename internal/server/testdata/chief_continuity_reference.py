"""Run with python -B and a read-only nanobot checkout. See chief-continuity.md."""
import asyncio
import os
from pathlib import Path
import subprocess
import sys
import tempfile

repo = Path(sys.argv[1]).resolve()
assert subprocess.check_output(["git", "-C", repo, "rev-parse", "HEAD"], text=True).strip() == "bb7ea5f40c3749ee7588c6ded6ac6a7ee70b8ed4"
sys.path[:0] = [str(repo), str(repo / "tests")]
home = tempfile.TemporaryDirectory()
for key in ("HOME", "USERPROFILE", "NANOBOT_HOME"):
    os.environ[key] = home.name

from agent.test_subagent_sessions import LLMResponse, MessageBus, ToolCallRequest, _ScriptedProvider, make_agent_loop
from loguru import logger
from nanobot.agent.dream import run_dream
from nanobot.cron.bound_runner import run_bound_cron_job
from nanobot.cron.service import CronService
from nanobot.cron.types import CronSchedule
from nanobot.cli.gateway_runtime import _heartbeat_has_active_tasks
from nanobot.utils.evaluator import evaluate_response, resolve_evaluator_prompt

logger.remove()


def tool(name, **kwargs):
    return LLMResponse(content=None, finish_reason="tool_calls", tool_calls=[
        ToolCallRequest(id="call_" + name, name=name, arguments=kwargs)])


async def archive(root):
    first = "Ship Atlas R-164. Blocker: legal signoff. Region A. Read report.txt."
    second = "Correction: replace the region with Region B."
    (root / "report.txt").write_text("NOISE" * 8000)
    replies = iter([tool("read_file", path="report.txt"), LLMResponse(content="Noted."),
                    LLMResponse(content="[ephemeral] Ship Atlas R-164. Blocker: legal signoff. Region A."),
                    LLMResponse(content="Noted."), LLMResponse(content="[correction] Region B."),
                    LLMResponse(content="ok")])
    provider = _ScriptedProvider(lambda _: next(replies))
    key = "telegram:1"
    loop = make_agent_loop(workspace=root, bus=MessageBus(), provider=provider)
    try:
        for prompt in (first, second):
            await loop.process_direct(prompt, session_key=key)
            assert await loop.consolidator.compact_idle_session(key, runtime=loop.llm_runtime())
    finally:
        await loop.aclose()
    loop = make_agent_loop(workspace=root, bus=MessageBus(), provider=provider)
    try:
        await loop.process_direct("Continue.", session_key=key)
        _, report, a, _, b, resumed = [str(c["messages"]) for c in provider.calls]
        assert report.count("NOISE") == 8000 and first in a and a.count("NOISE") == 8000
        assert second in b and "Region A." in b and "NOISE" not in b
        assert "Region B." in resumed and "R-164" not in resumed and "legal signoff" not in resumed
        print("164: first archive includes report; second includes A and B; resume B without R-164 or blocker")
    finally:
        await loop.aclose()


async def dream(root):
    initial, corrected, late = "Launch day: Monday", "Launch day: Friday", "Venue: Seattle"
    steps = iter(["read", "length", "retry", "memory", "index", "page", "stop", "late", "venue", "stop"])

    def reply(call):
        last = call["messages"][-1]["content"]
        if "previous attempt reached the output token limit" in str(last):
            return LLMResponse(content="", finish_reason="length")
        step = next(steps)
        if step in ("read", "retry", "late"):
            start = 3 if step == "late" else 1
            assert f"Read lines {start}-{3 if start == 3 else 2}" in last
            if step == "retry":
                store.append_history(late)
            return tool("read_file", path=str(store.history_file), offset=start, limit=1 if start == 3 else 2)
        if step in ("length", "memory"):
            assert initial in last and "Correction: " + corrected in last and late not in last
        if step == "length":
            return LLMResponse(content="", finish_reason="length")
        if step == "venue":
            assert late in last and initial not in last
        if step == "stop":
            return LLMResponse(content="Done")
        path, content = {"memory": ("MEMORY.md", corrected), "index": ("wiki/index.md", "[Launch](launch.md)"),
                         "page": ("wiki/launch.md", corrected), "venue": ("MEMORY.md", corrected + "\n" + late)}[step]
        return tool("write_file", path=str(root / "memory" / path), content=content)

    loop = make_agent_loop(workspace=root, bus=MessageBus(), provider=_ScriptedProvider(reply))
    store = loop.context.memory
    store.git.init()
    store.append_history(initial)
    store.append_history("Correction: " + corrected)
    try:
        for cursor in (0, 2, 3):
            result = await run_dream(loop, commit_prefix="dream: manual run")
            assert store.get_last_dream_cursor() == cursor and bool(result.commit_sha) == bool(cursor)
            assert result.error == (None if cursor else "empty_final_response_length")
            print("166:", cursor, result.error, "committed:", bool(result.commit_sha))
        assert store.read_memory().strip() == corrected + "\n" + late
        assert (store.wiki_dir / "launch.md").read_text().strip() == corrected
    finally:
        await loop.aclose()


async def delivery(root):
    task = "## Active Tasks\n- Check deployment"
    unchanged = "Deployment unchanged."
    assert not _heartbeat_has_active_tasks("## Active Tasks\n") and _heartbeat_has_active_tasks(task)
    for response, decision in [(unchanged, False), (unchanged, None), ("Deployment ready.", True)]:
        answer = tool("evaluate_notification", should_notify=decision) if decision is not None else LLMResponse(content="", finish_reason="error")
        notify = await evaluate_response(response, task, _ScriptedProvider(lambda _: answer), "test-model", resolve_evaluator_prompt(root))
        print("167: heartbeat", response, decision, notify)
        assert notify == bool(decision)
    cron = CronService(root / "jobs.json")
    provider = _ScriptedProvider(lambda _: LLMResponse(content=unchanged))
    loop = make_agent_loop(workspace=root, bus=MessageBus(), provider=provider, cron_service=cron)
    try:
        job = cron.add_job("Reminder", CronSchedule(kind="every", every_ms=86400000), "Check deployment",
                           session_key="telegram:42:topic:7", origin_channel="telegram", origin_chat_id="42")
        result = await asyncio.wait_for(run_bound_cron_job(job, agent=loop, cron=cron), 5)
        assert result.response == unchanged and not result.error and len(provider.calls) == 1
        assert "Check deployment" in str(provider.calls[0]["messages"])
        print("167: bound cron", result.response)
    finally:
        await loop.aclose()


async def main():
    for fn in (archive, dream, delivery):
        root = Path(home.name) / fn.__name__
        root.mkdir()
        await fn(root)


asyncio.run(main())
