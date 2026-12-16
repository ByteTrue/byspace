"""Compare the same turns at nanobot's replay boundary and Pi's model boundary.

uv run --no-project --with json-repair --with loguru --with filelock --with pydantic --with httpx --with platformdirs python -B internal/server/testdata/chief_session_history.py --nanobot /path/to/nanobot
CHIEF_TEST_PI_JS=/path/to/pi-coding-agent/dist/cli.js GOFLAGS=-p=2 go test ./internal/server -run '^TestChiefSessionHistory$' -v -count=1
"""

from http.server import BaseHTTPRequestHandler, HTTPServer
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory
from threading import Thread, Timer


ORIGINAL = "For Orion, use the amber cover (proof A-17)."
ABANDONED = "For Orion, cancel the print run and use red."
CURRENT = "For Orion, use blue instead. Wait for approval."
SUMMARY = "Orion: blue cover chosen, waiting for approval."
CONTINUE = "Continue the current work."
QUERY = "Find the original Orion wording and compare the abandoned branch."


def nanobot(repo, root):
    rev = subprocess.check_output(["git", "-C", repo, "rev-parse", "HEAD"], text=True)
    assert rev.strip() == "bb7ea5f40c3749ee7588c6ded6ac6a7ee70b8ed4"
    sys.path.insert(0, repo)
    from nanobot.session.manager import SessionManager

    sessions = SessionManager(root / "workspace", sessions_root=root / "sessions")
    old = sessions.get_or_create("abandoned")
    old.add_message("user", ORIGINAL)
    old.add_message("assistant", "OK")
    old.add_message("user", ABANDONED)
    old.add_message("assistant", "OK")
    sessions.save(old)
    main = sessions.fork_session_before_user_index("abandoned", "main", 1)
    main.add_message("user", CURRENT)
    main.add_message("assistant", "OK")
    main.commit_summary_checkpoint(SUMMARY)
    main.add_message("user", CONTINUE)
    sessions.save(main)
    main = sessions.read_session_snapshot("main")
    replay = json.dumps(main.get_history())
    assert main.metadata["_last_summary"]["text"] == SUMMARY
    assert CONTINUE in replay and ORIGINAL not in replay and ABANDONED not in replay, replay
    main.add_message("assistant", "OK")
    main.add_message("user", QUERY)
    assert ORIGINAL not in json.dumps(main.get_history())
    assert main.messages[0]["content"] == ORIGINAL
    assert main.messages[2]["content"] == CURRENT
    assert ABANDONED not in json.dumps(main.messages)
    assert sessions.read_session_snapshot("abandoned").messages[2]["content"] == ABANDONED
    sessions.delete_session("main")
    assert sessions.read_session_snapshot("main") is None
    print("nanobot: saved summary, suffix replay, separate fork transcripts, deleted main unavailable")


class Model(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        self.server.requests.append(body["messages"])
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        # Echo the actual lookup, including failures, through Pi's visible reply.
        last = body["messages"][-1]
        reply = last["content"] if last["role"] == "tool" else self.server.reply
        delta = {"role": "assistant", "content": reply}
        finish = "stop"
        if self.server.tools:
            name, args = self.server.tools.pop(0)
            delta = {"role": "assistant", "tool_calls": [{"index": 0, "id": f"call_{len(self.server.requests)}",
                     "type": "function", "function": {"name": name, "arguments": json.dumps(args)}}]}
            finish = "tool_calls"
        for part, reason in [(delta, None), ({}, finish)]:
            chunk = {"id": "chatcmpl-1", "object": "chat.completion.chunk", "model": "fixture",
                     "choices": [{"index": 0, "delta": part, "finish_reason": reason}]}
            self.wfile.write(f"data: {json.dumps(chunk)}\n\n".encode())
        self.wfile.write(b"data: [DONE]\n\n")


def pi(cli, workspace, root):
    env = {k: os.environ[k] for k in ("PATH", "SystemRoot", "ComSpec", "WINDIR", "ProgramFiles", "PATHEXT") if k in os.environ}
    for key in "HOME USERPROFILE APPDATA LOCALAPPDATA TEMP TMP PI_CODING_AGENT_DIR BYSPACE_HOME".split():
        env[key] = str(root)
    with HTTPServer(("127.0.0.1", 0), Model) as model:
        model.requests = []
        model.tools = []
        model.reply = "OK"
        Thread(target=model.serve_forever, daemon=True).start()
        provider = {"baseUrl": f"http://127.0.0.1:{model.server_port}/v1", "api": "openai-completions",
                    "apiKey": "loopback-only", "models": [{"id": "fixture", "contextWindow": 131072, "maxTokens": 2048}]}
        (root / "models.json").write_text(json.dumps({"providers": {"looptest": provider}}))
        (root / "settings.json").write_text(json.dumps({"compaction": {"keepRecentTokens": 1}}))
        # RPC fork creates a different file. Exercise /tree within one transcript instead.
        extension = root / "branch.ts"
        extension.write_text('''export default function(pi) {
          pi.registerCommand("back", {handler: async (id, ctx) => {
            await ctx.navigateTree(id, {summarize: false});
          }});
        }''')
        session = root / "isolated.jsonl"
        args = ["node", cli, "--offline", "--mode", "rpc", "--no-extensions", "-e", str(extension),
                "--session", str(session), "--provider", "looptest", "--model", "fixture", "--tools", "bash,read"]
        with subprocess.Popen(args, env=env, cwd=workspace, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                              text=True, encoding="utf-8") as proc:
            timeout = Timer(30, proc.kill)
            timeout.start()
            try:
                scenario(proc, model, session)
            finally:
                timeout.cancel()
                proc.kill()
                model.shutdown()


def scenario(proc, model, session):
    def rpc(command, **params):
        print(json.dumps(dict(type=command, **params)), file=proc.stdin, flush=True)
        for line in proc.stdout:
            event = json.loads(line)
            if event["type"] == "response":
                assert event["success"], event
                return event.get("data")
        raise RuntimeError(f"Pi stopped during {command}")

    def turn(text):
        rpc("prompt", message=text)
        for line in proc.stdout:
            event = json.loads(line)
            if event["type"] == "agent_settled":
                return rpc("get_last_assistant_text")["text"]
            if event["type"] == "message_end" and event["message"].get("errorMessage"):
                raise RuntimeError(event["message"]["errorMessage"])
        raise RuntimeError("Pi stopped during turn")

    assert turn(ORIGINAL) == "OK"
    fork = rpc("get_tree")["leafId"]
    assert turn(ABANDONED) == "OK"
    rpc("prompt", message="/back " + fork)
    assert rpc("get_tree")["leafId"] == fork
    assert turn(CURRENT) == "OK"
    before = len(model.requests)
    model.reply = SUMMARY
    rpc("compact")
    compacted = json.dumps(model.requests[before:])
    assert ORIGINAL in compacted and CURRENT in compacted and ABANDONED not in compacted
    model.reply = "OK"
    assert turn(CONTINUE) == "OK"
    replay = json.dumps(model.requests[-1])
    assert SUMMARY in replay and CONTINUE in replay and ORIGINAL not in replay and ABANDONED not in replay
    assert "session-history/SKILL.md" in replay and "Original Pi transcript unavailable" not in replay
    print("Pi: continued after native compaction without original or abandoned wording")
    model.tools = [("read", {"path": ".agents/skills/session-history/SKILL.md"})]
    turn("Load the workspace skill for original wording.")
    last = model.requests[-1][-1]
    assert last["role"] == "tool" and "PI_SESSION_FILE" in last["content"], last
    skill = last["content"]
    assert "```bash" in skill, "no runnable branch lookup in the loaded skill"
    command = skill.split("```bash", 1)[1].split("```", 1)[0].strip().replace("TOPIC", "Orion")

    def lookup(command, query=QUERY):
        model.tools = [("bash", {"command": command})]
        reply = turn(query)
        result = model.requests[-1][-1]
        assert result["role"] == "tool" and reply.strip() == result["content"].strip(), result
        return reply

    messages = rpc("get_fork_messages")["messages"]
    ids = {msg["text"]: msg["entryId"] for msg in messages}
    active = lookup(command, "Find the original wording on the current branch.")
    assert json.loads(active) == [
        {"id": ids[ORIGINAL], "branch": "active", "text": ORIGINAL},
        {"id": ids[CURRENT], "branch": "active", "text": CURRENT},
    ], active
    print(active)
    compare = command.replace("'Orion'", "'Orion' all")
    comparison = lookup(compare)
    hits = json.loads(comparison)
    assert {"id": ids[ABANDONED], "branch": "abandoned", "text": ABANDONED} in hits, hits
    assert {"id": ids[CURRENT], "branch": "active", "text": CURRENT} in hits, hits
    print(comparison)
    # Pi can recreate a headerless tail on the next append. Check the live tool result,
    # not earlier quotes still visible in the model's context.
    session.unlink()
    missing = lookup(compare)
    assert "Original Pi transcript unavailable" in missing and ORIGINAL not in missing, missing
    print(missing)


if __name__ == "__main__":
    with TemporaryDirectory() as temp:
        if sys.argv[1] == "--nanobot":
            nanobot(sys.argv[2], Path(temp))
        else:
            pi(sys.argv[2], sys.argv[3], Path(temp))
