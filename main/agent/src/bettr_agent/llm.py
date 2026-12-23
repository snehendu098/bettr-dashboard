import asyncio
import json
import logging
from collections.abc import AsyncGenerator
from contextlib import aclosing
from dataclasses import dataclass
from typing import Any

from openai import AsyncOpenAI, OpenAIError

from . import prompts
from .backend import Line

log = logging.getLogger(__name__)

Message = dict[str, Any]


@dataclass
class ToolCall:
    id: str = ""
    name: str = ""
    arguments: str = ""


class LLMUnavailable(Exception):
    pass


class LLM:
    def __init__(
        self, base_url: str, api_key: str, model: str, fallback: str, first_token: float
    ) -> None:
        # Retrying the same model would leave the caller in silence, so we switch instead.
        self._client = AsyncOpenAI(base_url=base_url, api_key=api_key, max_retries=0, timeout=20)
        self._models = [model, fallback]
        self._first_token = first_token

    async def aclose(self) -> None:
        await self._client.close()

    def _options(self, model: str) -> dict[str, Any]:
        return {"reasoning_effort": "low"} if "gpt-oss" in model else {}

    async def stream(self, messages: list[Message]) -> AsyncGenerator[str | list[ToolCall]]:
        """Yields text as it arrives, then any tool calls. Falls back only before first output."""
        for model in self._models:
            started = False
            try:
                async with aclosing(self._stream(model, messages)) as items:
                    async for item in items:
                        started = True
                        yield item
                return
            except (OpenAIError, TimeoutError) as e:
                log.warning("model %s failed (started=%s): %r", model, started, e)
                if started:
                    return
        raise LLMUnavailable

    async def _stream(
        self, model: str, messages: list[Message]
    ) -> AsyncGenerator[str | list[ToolCall]]:
        calls: dict[int, ToolCall] = {}
        async with asyncio.timeout(self._first_token) as deadline:
            chunks = await self._client.chat.completions.create(  # pyright: ignore[reportCallIssue]
                model=model,
                messages=messages,  # pyright: ignore[reportArgumentType]
                tools=prompts.TOOLS,  # pyright: ignore[reportArgumentType]
                stream=True,
                max_completion_tokens=800,
                temperature=0.3,
                **self._options(model),
            )
            async with chunks:
                async for chunk in chunks:
                    deadline.reschedule(None)  # the model is responding
                    if not chunk.choices:
                        continue
                    delta = chunk.choices[0].delta
                    for part in delta.tool_calls or []:
                        call = calls.setdefault(part.index, ToolCall())
                        call.id = part.id or call.id
                        if part.function:
                            call.name += part.function.name or ""
                            call.arguments += part.function.arguments or ""
                    if delta.content:
                        yield delta.content
        if calls:
            yield list(calls.values())

    async def extract(self, transcript: list[Line]) -> dict[str, Any]:
        for model in self._models:
            try:
                r = await self._client.chat.completions.create(
                    model=model,
                    messages=[
                        {"role": "system", "content": prompts.EXTRACT},
                        {
                            "role": "user",
                            "content": "\n".join(
                                f"{line.role}: {line.text}" for line in transcript
                            ),
                        },
                    ],
                    response_format={
                        "type": "json_schema",
                        "json_schema": {
                            "name": "call_result",
                            "strict": True,
                            "schema": prompts.EXTRACT_SCHEMA,
                        },
                    },
                    temperature=0,
                    **self._options(model),
                )
                return json.loads(r.choices[0].message.content or "")
            except (OpenAIError, ValueError) as e:
                log.warning("extraction with %s failed: %r", model, e)
        raise LLMUnavailable
