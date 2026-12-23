"""Runs the real server, agent and database. Only the model and phone network are stubbed."""

import asyncio
import json
import os
import re
import socket
import subprocess
import threading
import time
from pathlib import Path

import httpx
import psycopg
import pytest
import uvicorn
from fastapi import FastAPI, Request
from fastapi.responses import StreamingResponse
from websockets.asyncio.client import connect

ROOT = Path(__file__).parents[1]
ADMIN = os.environ.get("TEST_DATABASE_URL", "postgres://postgres:dev@localhost:55432/postgres")
SECRET = "e2e-secret"
PHONE = "+14155550123"


def free_port() -> int:
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def finding(field, value, evidence):
    return {"field": field, "value": value, "certainty": "confirmed", "evidence": evidence}


model = FastAPI()


@model.post("/chat/completions")
async def completions(req: Request):
    body = await req.json()
    if not body.get("stream"):
        result = {
            "summary": "Denied for a missing operative report.",
            "unresolved_questions": ["Is there a fax number?"],
            "findings": [
                finding("denial_reason", "Missing report", "we never got the operative report"),
                finding("deadline", "May 1", "you have until May first"),  # never said
            ],
        }
        return {
            "id": "1", "object": "chat.completion", "created": 0, "model": "stub",
            "choices": [{"index": 0, "finish_reason": "stop",
                         "message": {"role": "assistant", "content": json.dumps(result)}}],
        }  # fmt: skip

    last = body["messages"][-1]
    text, tool = "Thanks. What else?", None
    if last["role"] == "tool":
        text = f"Result was {last['content']}"
    elif "date of birth" in last["content"]:
        tool = ("get_patient_verification_details", {})
    elif "operative report" in last["content"]:
        tool = (
            "record_finding",
            finding("required_document", "Operative report", "we never got the operative report"),
        )

    async def chunks():
        def chunk(delta):
            data = {"id": "1", "object": "chat.completion.chunk", "created": 0, "model": "stub",
                    "choices": [{"index": 0, "delta": delta}]}  # fmt: skip
            return f"data: {json.dumps(data)}\n\n"

        if tool:
            fn = {"name": tool[0], "arguments": json.dumps(tool[1])}
            yield chunk(
                {"tool_calls": [{"index": 0, "id": "t1", "type": "function", "function": fn}]}
            )
        else:
            for word in re.findall(r"\S+\s*", text):
                yield chunk({"content": word})
        yield "data: [DONE]\n\n"

    return StreamingResponse(chunks(), media_type="text/event-stream")


class Stack:
    def __init__(self, tmp: Path):
        self.db = f"e2e_{os.getpid()}"
        with psycopg.connect(ADMIN, autocommit=True) as c:
            c.execute(f"CREATE DATABASE {self.db}")
        self.dsn = ADMIN.rsplit("/", 1)[0] + "/" + self.db
        api, agent, llm = free_port(), free_port(), free_port()
        self.api = httpx.Client(base_url=f"http://127.0.0.1:{api}", timeout=10)
        self.relay = f"ws://127.0.0.1:{agent}/relay"
        self.log = tmp / "server.log"
        self._llm = uvicorn.Server(uvicorn.Config(model, port=llm, log_level="warning"))
        threading.Thread(target=self._llm.run, daemon=True).start()
        env = os.environ | {
            "ADDR": f"127.0.0.1:{api}", "DATABASE_URL": self.dsn, "AGENT_SECRET": SECRET,
            "HASH_KEY": "k", "TWILIO_MODE": "fake", "DEMO_MAX_CALLS_PER_PHONE": "4",
            "DEMO_MAX_CALLS_PER_IP_HOUR": "50", "DEMO_MAX_ACTIVE_CALLS": "2",
            "BACKEND_URL": f"http://127.0.0.1:{api}", "LLM_API_KEY": "x",
            "LLM_BASE_URL": f"http://127.0.0.1:{llm}", "RECONNECT_GRACE_SECONDS": "1",
        }  # fmt: skip
        binary = tmp / "bettr"
        subprocess.run(
            ["go", "build", "-o", binary, "./cmd/bettr"], cwd=ROOT / "server", check=True
        )
        cmd = ["uvicorn", "bettr_agent.main:app", "--port", str(agent)]
        self._procs = [
            subprocess.Popen([binary], env=env, stderr=self.log.open("w")),
            subprocess.Popen(cmd, env=env, stderr=(tmp / "agent.log").open("w")),
        ]
        self._wait(f"http://127.0.0.1:{api}/healthz")
        self._wait(f"http://127.0.0.1:{agent}/healthz")

    def _wait(self, url):
        for _ in range(100):
            try:
                if httpx.get(url).status_code == 204:
                    return
            except httpx.HTTPError:
                pass
            time.sleep(0.1)
        raise AssertionError(f"{url} never came up: {self.log.read_text()}")

    def start(self, phone=PHONE, **over):
        body = {
            "scenario_id": "missing-documents",
            "phone": phone,
            "code": "000000",
            "consent": True,
        }
        return self.api.post("/api/demo/calls", json=body | over)

    def call(self, phone):
        r = self.start(phone)
        assert r.status_code == 201, r.text
        tokens = re.findall(r'"simulator_token":"([^"]+)"', self.log.read_text())
        return r.json()["investigation_id"], tokens[-1]

    def get(self, inv):
        return self.api.get(f"/api/investigations/{inv}").json()

    async def finished(self, inv):
        for _ in range(60):
            if (got := self.get(inv))["status"] not in ("dialing", "in_progress"):
                return got
            await asyncio.sleep(0.1)
        raise AssertionError("investigation never finished")

    def events(self, inv):
        with psycopg.connect(self.dsn) as c:
            q = "SELECT kind, payload FROM call_events WHERE investigation_id = %s ORDER BY id"
            return c.execute(q, (inv,)).fetchall()

    def close(self):
        for p in self._procs:
            p.terminate()
        for p in self._procs:
            p.wait(15)
        self._llm.should_exit = True
        with psycopg.connect(ADMIN, autocommit=True) as c:
            c.execute(f"DROP DATABASE {self.db} WITH (FORCE)")


@pytest.fixture(scope="module")
def stack(tmp_path_factory):
    s = Stack(tmp_path_factory.mktemp("e2e"))
    yield s
    s.close()


async def setup(ws, token, sid):
    await ws.send(
        json.dumps({"type": "setup", "callSid": sid, "customParameters": {"token": token}})
    )


async def say(ws, text):
    await ws.send(json.dumps({"type": "prompt", "voicePrompt": text, "last": True}))
    out = ""
    while True:
        m = json.loads(await asyncio.wait_for(ws.recv(), 5))
        out += m.get("token", "")
        if m.get("last"):
            return out


async def test_call_becomes_a_verified_result(stack):
    inv, token = stack.call("+14155550101")
    async with connect(stack.relay) as ws:
        await setup(ws, token, "CA1")
        assert "1971-04-18" in await say(ws, "What is the patient's date of birth?")
        reply = await say(ws, "It was denied, we never got the operative report.")
        assert '"saved_as":"confirmed"' in reply.replace(" ", "")

    got = await stack.finished(inv)
    assert got["status"] == "completed"
    result = got["result"]
    assert (result["next_action"], result["human_review"]) == ("send_documents", True)
    certainty = {f["field"]: f["certainty"] for f in result["findings"]}
    # The model invented the deadline, so the server refuses to call it confirmed.
    assert certainty == {
        "required_document": "confirmed", "denial_reason": "confirmed", "deadline": "uncertain",
    }  # fmt: skip
    kinds = [k for k, _ in stack.events(inv)]
    assert kinds[0] == "status" and kinds[-1] == "status"
    assert {"tool_call", "tool_result", "metric", "result"} <= set(kinds)


async def test_dropped_socket_resumes_the_same_call(stack):
    inv, token = stack.call("+14155550102")
    ws = await connect(stack.relay)
    await setup(ws, token, "CA2")
    await say(ws, "Hello, this is Sam.")
    ws.transport.abort()
    await asyncio.sleep(0.2)
    async with connect(stack.relay) as ws:
        await setup(ws, token, "CA2")
        assert await say(ws, "Are you there?") == "Thanks. What else?"
        assert stack.get(inv)["status"] == "in_progress"
    assert (await stack.finished(inv))["status"] == "completed"


async def test_lost_socket_still_closes_the_investigation(stack):
    inv, token = stack.call("+14155550103")
    ws = await connect(stack.relay)
    await setup(ws, token, "CA3")
    ws.transport.abort()
    got = await stack.finished(inv)
    assert (got["status"], got["result"]["end_reason"]) == ("failed", "connection_lost")


async def test_token_only_works_for_one_call(stack):
    inv, token = stack.call("+14155550104")
    async with connect(stack.relay) as ws:
        await setup(ws, token, "CA4")
        await say(ws, "Hello")
        for bad_token, sid in [(token, "CA-other"), ("guess", "CA4")]:
            async with connect(stack.relay) as intruder:
                await setup(intruder, bad_token, sid)
                await asyncio.wait_for(intruder.wait_closed(), 5)
                assert intruder.close_code == 1008
    await stack.finished(inv)


def test_stream_replays_and_resumes(stack):
    with psycopg.connect(stack.dsn) as c:
        q = """SELECT investigation_id::text, array_agg(id ORDER BY id) FROM call_events
               GROUP BY 1 ORDER BY count(*) DESC LIMIT 1"""
        inv, ids = c.execute(q).fetchone()

    def read(count, headers=None):
        seen = []
        with stack.api.stream("GET", f"/api/investigations/{inv}/events", headers=headers) as r:
            for line in r.iter_lines():
                if line.startswith("id: "):
                    seen.append(int(line[4:]))
                if len(seen) == count:
                    return seen

    assert read(len(ids)) == ids
    assert read(len(ids) - 2, {"Last-Event-ID": str(ids[1])}) == ids[2:]


def test_agent_api_needs_the_secret(stack):
    r = stack.api.post("/agent/sessions", json={"token": "x", "call_sid": "y"})
    assert r.status_code == 401
    assert stack.api.post("/twilio/status", data={"CallSid": "CA1"}).status_code == 403


@pytest.mark.parametrize(
    "over, code",
    [
        ({"consent": False}, "consent"),
        ({"phone": "+447700900123"}, "phone"),
        ({"code": "123456"}, "code"),
        ({"scenario_id": "nope"}, "scenario"),
    ],
)
def test_bad_requests_never_dial(stack, over, code):
    r = stack.start(**over)
    assert (r.status_code, r.json()["error"]) == (422, code)


def test_parallel_requests_cannot_beat_the_line_limit(stack):
    from concurrent.futures import ThreadPoolExecutor

    with ThreadPoolExecutor(8) as pool:
        codes = list(pool.map(lambda i: stack.start(f"+1415555020{i}").status_code, range(8)))
    assert sorted(codes) == [201, 201] + [429] * 6
