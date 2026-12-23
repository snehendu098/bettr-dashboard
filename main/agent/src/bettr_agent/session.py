"""One phone call: turn-taking, interruptions, silence, tools and wrap-up."""

import asyncio
import json
import logging
import time
from collections.abc import AsyncGenerator, Awaitable, Callable
from contextlib import aclosing
from typing import Any, Protocol

from starlette.websockets import WebSocketDisconnect

from . import prompts
from .backend import CallContext, Line
from .llm import LLMUnavailable, Message, ToolCall

log = logging.getLogger(__name__)

Send = Callable[[dict[str, Any]], Awaitable[None]]
MAX_ROUNDS = 6
NUDGES = ["Are you still there?", "I'm still on the line whenever you're ready."]
TROUBLE = "Sorry, I didn't catch that. Could you say it again?"
GIVE_UP = "I'm having technical trouble, so someone from the hospital will call back. Goodbye."


class BackendLike(Protocol):
    async def events(self, investigation: str, events: list[dict[str, Any]]) -> None: ...
    async def tool(self, investigation: str, name: str, args: dict[str, str]) -> str: ...
    async def complete(self, investigation: str, body: dict[str, Any]) -> None: ...


class LLMLike(Protocol):
    def stream(self, messages: list[Message]) -> AsyncGenerator[str | list[ToolCall]]: ...
    async def extract(self, transcript: list[Line]) -> dict[str, Any]: ...


def speaking_seconds(text: str) -> float:
    """Rough playback time. Twilio does the speaking, so we can only estimate it."""
    return len(text) / 14


class Session:
    def __init__(
        self, ctx: CallContext, backend: BackendLike, llm: LLMLike, send: Send, silence: float
    ) -> None:
        self.ctx = ctx
        self._socket = send
        self.ended = False
        self._backend = backend
        self._llm = llm
        self._silence = silence
        # On a fresh call the server has already stored the greeting.
        self._lines = list(ctx.history) or [Line(role="agent", text=ctx.greeting)]
        self._history: list[Message] = [{"role": "system", "content": prompts.system(ctx)}]
        self._history += [
            {"role": "user" if line.role == "caller" else "assistant", "content": line.text}
            for line in self._lines
        ]
        self._turn: asyncio.Task[None] | None = None
        self._idle: asyncio.Task[None] | None = None
        self._nudges = 0
        self._failures = 0
        self._reason = "caller_hung_up"
        self._outbox: asyncio.Queue[dict[str, Any]] = asyncio.Queue()
        self._writer = asyncio.create_task(self._write_events())
        self._finishing: asyncio.Task[None] | None = None
        self._continue(ctx.greeting)

    # Messages from Twilio

    async def on_message(self, msg: dict[str, Any]) -> None:
        match msg.get("type"):
            case "prompt" if msg.get("last", True) and (msg.get("voicePrompt") or "").strip():
                await self._on_prompt(msg["voicePrompt"].strip())
            case "interrupt":
                await self._on_interrupt(
                    msg.get("utteranceUntilInterrupt") or "", msg.get("durationUntilInterruptMs")
                )
            case "error":
                log.warning("twilio error: %s", msg.get("description"))
                self._emit("agent_error", {"source": "twilio"})

    async def _on_prompt(self, text: str) -> None:
        heard_at = time.monotonic()
        if self.ended:
            return
        await self._stop_talking()
        self._nudges = 0
        self._history.append({"role": "user", "content": text})
        self._log_line("caller", text)
        self._turn = asyncio.create_task(self._respond(heard_at))

    async def _on_interrupt(self, heard: str, after_ms: int | None) -> None:
        if self.ended:
            return
        await self._stop_talking()
        # The model must not assume the caller heard words that were never played.
        for m in reversed(self._history):
            if m["role"] == "user":
                break
            if m["role"] == "assistant" and m.get("content"):
                m["content"] = f"{heard} [interrupted here]".strip()
                break
        self._emit("interrupt", {"heard": heard, "after_ms": after_ms})
        self._wait_for_caller("")

    async def _stop_talking(self) -> None:
        for task in (self._turn, self._idle):
            if task and not task.done():
                task.cancel()
                await asyncio.gather(task, return_exceptions=True)
        self._turn = self._idle = None

    # Agent turn

    async def _respond(self, heard_at: float) -> None:
        try:
            spoken = await self._run_turn(heard_at)
            self._failures = 0
        except LLMUnavailable:
            self._failures += 1
            self._emit("agent_error", {"source": "model"})
            if self._failures > 1:
                self._reason = "technical_failure"
                await self._hang_up(GIVE_UP)
                return
            spoken = TROUBLE
            await self._say(spoken)
        except Exception:
            log.exception("turn failed")
            self._emit("agent_error", {"source": "agent"})
            spoken = TROUBLE
            await self._say(spoken)
        if not self.ended:
            self._wait_for_caller(spoken)

    async def _run_turn(self, heard_at: float) -> str:
        spoken = ""
        waiting = True
        for _ in range(MAX_ROUNDS):
            text, calls = "", []
            try:
                async with aclosing(self._llm.stream(self._history)) as items:
                    async for item in items:
                        if isinstance(item, list):
                            calls = item
                            continue
                        if waiting and item.strip():
                            waiting = False
                            ms = round((time.monotonic() - heard_at) * 1000)
                            self._emit("metric", {"name": "first_token_ms", "value": ms})
                        text += item
                        await self._send({"type": "text", "token": item, "last": False})
            finally:
                # Also runs when interrupted, so partial speech is still on record.
                if text.strip():
                    self._history.append({"role": "assistant", "content": text})
                    self._log_line("agent", text.strip())
            if text:
                await self._send({"type": "text", "token": "", "last": True})
                spoken += text
            if not calls:
                if not spoken.strip():
                    raise LLMUnavailable
                return spoken

            results: list[Message] = []
            for call in calls:
                if call.name == "end_call":
                    args = _arguments(call) or {}
                    self._reason = args.get("reason") or "finished"
                    await self._hang_up(args.get("farewell") or "Thank you for your help. Goodbye.")
                    return spoken
                results.append(
                    {"role": "tool", "tool_call_id": call.id, "content": await self._run_tool(call)}
                )
            # Added together: a tool call without its result makes the history invalid.
            self._history.append(
                {
                    "role": "assistant",
                    "content": None,
                    "tool_calls": [
                        {
                            "id": c.id,
                            "type": "function",
                            "function": {"name": c.name, "arguments": c.arguments or "{}"},
                        }
                        for c in calls
                    ],
                }
            )
            self._history += results
        if not spoken.strip():
            raise LLMUnavailable
        return spoken

    async def _run_tool(self, call: ToolCall) -> str:
        args = _arguments(call)
        if args is None:
            return '{"error": "Arguments were not valid JSON. Try again."}'
        # The server checks evidence against the transcript, so that must be saved first.
        await self._outbox.join()
        return await self._backend.tool(self.ctx.investigation_id, call.name, args)

    async def _say(self, text: str) -> None:
        await self._send({"type": "text", "token": text, "last": True})
        self._history.append({"role": "assistant", "content": text})
        self._log_line("agent", text)

    async def _hang_up(self, farewell: str) -> None:
        """Speaking during the goodbye cancels this, and the call goes on."""
        await self._say(farewell)
        await asyncio.sleep(speaking_seconds(farewell) + 1.5)
        self.ended = True
        await self._send({"type": "end", "handoffData": json.dumps({"reason": self._reason})})

    # Silence

    def _wait_for_caller(self, spoken: str) -> None:
        self._idle = asyncio.create_task(self._watch_silence(speaking_seconds(spoken)))

    async def _watch_silence(self, delay: float) -> None:
        while True:
            await asyncio.sleep(delay + self._silence)
            self._emit("silence", {"count": self._nudges + 1})
            if self._nudges >= len(NUDGES):
                self._reason = "silence"
                await self._hang_up("I'll try again another time. Goodbye.")
                return
            nudge = NUDGES[self._nudges]
            self._nudges += 1
            await self._say(nudge)
            delay = speaking_seconds(nudge)

    # Records

    def _log_line(self, role: Any, text: str) -> None:
        self._lines.append(Line(role=role, text=text))
        self._emit("transcript", {"role": role, "text": text})

    def _emit(self, kind: str, payload: dict[str, Any]) -> None:
        self._outbox.put_nowait({"kind": kind, "payload": payload})

    async def _write_events(self) -> None:
        while True:
            batch = [await self._outbox.get()]
            while not self._outbox.empty():
                batch.append(self._outbox.get_nowait())
            try:
                await self._backend.events(self.ctx.investigation_id, batch)
            except Exception as e:
                log.error("lost %d events: %r", len(batch), e)
            for _ in batch:
                self._outbox.task_done()

    async def pause(self) -> None:
        """The socket dropped. Stop talking until Twilio reconnects."""
        await self._stop_talking()

    def resume(self, send: Send) -> None:
        self._socket = send
        self._continue("")

    def _continue(self, spoken: str) -> None:
        """Answers a question left hanging by a dropped socket, or else listens."""
        if self._lines[-1].role == "caller":
            self._turn = asyncio.create_task(self._respond(time.monotonic()))
        else:
            self._wait_for_caller(spoken)

    async def _send(self, msg: dict[str, Any]) -> None:
        try:
            await self._socket(msg)
        except (RuntimeError, WebSocketDisconnect):
            log.info("socket is closed, dropped a %s message", msg["type"])

    async def finish(self, reason: str | None = None) -> None:
        """Safe to call more than once; every caller waits for the same wrap-up."""
        if self._finishing is None:
            self._finishing = asyncio.create_task(self._finish(reason))
        await asyncio.shield(self._finishing)

    async def _finish(self, reason: str | None) -> None:
        self.ended = True
        await self._stop_talking()
        await self._outbox.join()
        self._writer.cancel()
        result: dict[str, Any] = {"summary": "", "findings": [], "unresolved_questions": []}
        if any(line.role == "caller" for line in self._lines):
            try:
                result = await self._llm.extract(self._lines)
            except LLMUnavailable:
                result["summary"] = "The call ended, but its summary could not be generated."
        try:
            await self._backend.complete(
                self.ctx.investigation_id, {**result, "end_reason": reason or self._reason}
            )
        except Exception:
            log.exception("could not complete investigation %s", self.ctx.investigation_id)


def _arguments(call: ToolCall) -> dict[str, str] | None:
    try:
        raw = json.loads(call.arguments or "{}")
    except ValueError:
        return None
    if not isinstance(raw, dict):
        return None
    return {k: v if isinstance(v, str) else json.dumps(v) for k, v in raw.items() if v is not None}
