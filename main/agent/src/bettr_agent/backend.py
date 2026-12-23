"""Client for the Go API, the agent's only route to claim data."""

import asyncio
import logging
from typing import Any, Literal

import httpx
from pydantic import BaseModel

log = logging.getLogger(__name__)


class Line(BaseModel):
    role: Literal["caller", "agent"]
    text: str


class CallContext(BaseModel):
    investigation_id: str
    hospital: str
    payer: str
    claim_number: str
    known_issue: str
    greeting: str
    previous: list[dict[str, Any]] = []
    history: list[Line]


class Backend:
    def __init__(self, base_url: str, secret: str) -> None:
        self._http = httpx.AsyncClient(
            base_url=base_url, headers={"Authorization": f"Bearer {secret}"}, timeout=5
        )

    async def aclose(self) -> None:
        await self._http.aclose()

    async def connect(self, token: str, call_sid: str) -> CallContext:
        r = await self._post("/agent/sessions", {"token": token, "call_sid": call_sid})
        r.raise_for_status()
        return CallContext.model_validate(r.json())

    async def events(self, investigation: str, events: list[dict[str, Any]]) -> None:
        r = await self._post(f"/agent/investigations/{investigation}/events", {"events": events})
        r.raise_for_status()

    async def tool(self, investigation: str, name: str, args: dict[str, str]) -> str:
        """Returns JSON for the model. Failures come back as text it can act on."""
        try:
            r = await self._http.post(
                f"/agent/investigations/{investigation}/tools/{name}", json=args
            )
        except httpx.HTTPError as e:
            log.warning("tool %s unreachable: %r", name, e)
            return '{"error": "That system is unavailable. Carry on without it."}'
        if r.is_error:
            log.warning("tool %s returned %s", name, r.status_code)
        return r.text

    async def complete(self, investigation: str, body: dict[str, Any]) -> None:
        r = await self._post(f"/agent/investigations/{investigation}/complete", body)
        r.raise_for_status()

    async def _post(self, path: str, body: Any) -> httpx.Response:
        """Retries only when the request never reached the server or it was down."""
        for delay in (0.2, 1.0, None):
            try:
                r = await self._http.post(path, json=body)
                if r.status_code not in (502, 503, 504) or delay is None:
                    return r
            except httpx.ConnectError:
                if delay is None:
                    raise
            await asyncio.sleep(delay)
        raise AssertionError("unreachable")
