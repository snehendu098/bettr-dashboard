import asyncio
import json
import re
from pathlib import Path

import pytest

from bettr_agent import prompts, session
from bettr_agent.backend import CallContext, Line
from bettr_agent.llm import LLMUnavailable, ToolCall
from bettr_agent.session import Session

CTX = CallContext(
    investigation_id="inv",
    hospital="Lakeside",
    payer="Northwind",
    claim_number="C-1",
    known_issue="Denied",
    greeting="Hi.",
    history=[],
)


class FakeLLM:
    """Each turn is a list of text parts, tool-call lists, sleeps or errors."""

    def __init__(self, *turns):
        self.turns = list(turns)
        self.seen = []

    async def stream(self, messages):
        self.seen.append([dict(m) for m in messages])
        for part in self.turns.pop(0):
            if isinstance(part, type) and issubclass(part, Exception):
                raise part
            if isinstance(part, float):
                await asyncio.sleep(part)
            else:
                yield part

    async def extract(self, transcript):
        return {"summary": "done", "findings": [], "unresolved_questions": []}


class FakeBackend:
    def __init__(self):
        self.log = []
        self.completed = []

    async def events(self, investigation, events):
        await asyncio.sleep(0.005)
        self.log += [(e["kind"], e["payload"]) for e in events]

    async def tool(self, investigation, name, args):
        self.log.append(("tool", name))
        return '{"ok": true}'

    async def complete(self, investigation, body):
        self.completed.append(body)


class Call:
    def __init__(self, *turns, silence=5.0, ctx=CTX):
        self.sent = []
        self.llm = FakeLLM(*turns)
        self.backend = FakeBackend()
        self.s = Session(ctx, self.backend, self.llm, self._send, silence)

    async def _send(self, msg):
        self.sent.append(msg)

    async def say(self, text, wait=0.05):
        await self.s.on_message({"type": "prompt", "voicePrompt": text, "last": True})
        await asyncio.sleep(wait)

    @property
    def spoken(self):
        return "".join(m.get("token", "") for m in self.sent)


@pytest.fixture(autouse=True)
def fast_speech(monkeypatch):
    monkeypatch.setattr(session, "speaking_seconds", lambda text: 0)


async def test_streams_and_marks_end_of_reply():
    c = Call(["Which ", "documents?"])
    await c.say("It was denied.")
    assert [m["last"] for m in c.sent] == [False, False, True]
    assert c.spoken == "Which documents?"
    await c.s.finish()
    kinds = [k for k, _ in c.backend.log]
    assert kinds.count("transcript") == 2
    assert "metric" in kinds


async def test_transcript_is_saved_before_a_tool_runs():
    call = ToolCall("1", "record_finding", '{"field": "deadline"}')
    c = Call([[call]], ["Got it."])
    await c.say("The deadline is Friday.")
    kinds = [k for k, _ in c.backend.log]
    assert kinds.index("transcript") < kinds.index("tool")
    roles = [m["role"] for m in c.llm.seen[1]]
    assert roles[-3:] == ["user", "assistant", "tool"]
    await c.s.finish()


async def test_interrupt_stops_speech_and_keeps_only_what_was_heard():
    c = Call(["I need the reference ", 5.0, "never said"], ["Go ahead."])
    await c.say("Hello")
    await c.s.on_message({"type": "interrupt", "utteranceUntilInterrupt": "I need the"})
    await c.say("Wait, I have more.")
    assert "never said" not in c.spoken
    heard = [m["content"] for m in c.llm.seen[1] if m["role"] == "assistant"]
    assert heard[-1] == "I need the [interrupted here]"
    await c.s.finish()


async def test_interrupted_tool_call_leaves_history_valid():
    c = Call([[ToolCall("1", "get_claim_details", "{}")]], ["Yes?"])

    async def slow(*_):
        await asyncio.sleep(5)
        return "{}"

    c.backend.tool = slow
    await c.say("What was billed?")
    await c.say("Never mind.")
    assert not any(m.get("tool_calls") for m in c.llm.seen[1])
    await c.s.finish()


async def test_speaking_during_goodbye_keeps_the_call_open():
    bye = ToolCall("1", "end_call", '{"farewell": "Goodbye.", "reason": "finished"}')
    c = Call([[bye]], ["Yes, go on."])
    await c.say("That's all.")
    await c.say("Oh, one more thing.")
    await asyncio.sleep(1.6)
    assert c.spoken == "Goodbye.Yes, go on."
    assert not any(m["type"] == "end" for m in c.sent)
    await c.s.finish()


async def test_end_call_hangs_up():
    bye = ToolCall("1", "end_call", '{"farewell": "Goodbye.", "reason": "finished"}')
    c = Call([[bye]])
    await c.say("That's all.", wait=1.7)
    assert json.loads(c.sent[-1]["handoffData"]) == {"reason": "finished"}
    await c.s.finish()
    await c.s.finish()
    assert [b["end_reason"] for b in c.backend.completed] == ["finished"]


async def test_model_outage_apologizes_then_ends():
    c = Call([LLMUnavailable], [LLMUnavailable])
    await c.say("Hello")
    assert c.spoken == session.TROUBLE
    await c.say("Hello?", wait=1.7)
    assert c.sent[-1]["type"] == "end"
    await c.s.finish()


async def test_silence_nudges_then_ends():
    c = Call(silence=0.05)
    await asyncio.sleep(1.9)
    assert all(n in c.spoken for n in session.NUDGES)
    assert c.sent[-1]["type"] == "end"
    await c.s.finish()
    assert c.backend.completed[0]["end_reason"] == "silence"


async def test_reconnect_answers_the_pending_question():
    ctx = CTX.model_copy(
        update={"history": [Line(role="agent", text="Hi."), Line(role="caller", text="Claim?")]}
    )
    c = Call(["C-1."], ctx=ctx)
    await asyncio.sleep(0.05)
    assert c.spoken == "C-1."
    await c.s.finish()


async def test_malformed_arguments_go_back_to_the_model():
    c = Call([[ToolCall("1", "record_finding", "{oops")]], ["Sorry, again?"])
    await c.say("Hi")
    assert "not valid JSON" in c.llm.seen[1][-1]["content"]
    await c.s.finish()


def test_fields_match_the_server():
    go = Path(__file__).parents[2] / "server/internal/calls/findings.go"
    block = re.search(r"var Fields = \[\]string\{(.*?)\}", go.read_text(), re.S)
    assert block and re.findall(r'"(\w+)"', block[1]) == prompts.FIELDS
