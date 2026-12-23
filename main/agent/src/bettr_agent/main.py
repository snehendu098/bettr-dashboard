"""Twilio ConversationRelay endpoint."""

import asyncio
import logging
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from typing import Any

import httpx
from fastapi import FastAPI, WebSocket, WebSocketDisconnect
from twilio.request_validator import RequestValidator

from .backend import Backend
from .config import settings
from .llm import LLM
from .session import Session

logging.basicConfig(level=logging.INFO)
# Request logs would include investigation ids on every event.
logging.getLogger("httpx").setLevel(logging.WARNING)
log = logging.getLogger(__name__)

# Twilio reopens the socket after 1001, 1006, 1011, 1012 and 1013. uvicorn reports a lost
# connection as 1005, so that counts too, even though a plain close can also look like 1005.
RETRIED = {1001, 1005, 1006, 1011, 1012, 1013}

sessions: dict[str, Session] = {}
waiting: dict[str, asyncio.Task[None]] = {}


@asynccontextmanager
async def lifespan(app: FastAPI) -> AsyncIterator[None]:
    s = settings()
    app.state.backend = Backend(s.backend_url, s.agent_secret)
    app.state.llm = LLM(
        s.llm_base_url,
        s.llm_api_key,
        s.llm_model,
        s.llm_fallback_model,
        s.llm_first_token_seconds,
    )
    yield
    for task in waiting.values():
        task.cancel()
    await asyncio.gather(*(x.finish("server_restart") for x in list(sessions.values())))
    await app.state.backend.aclose()
    await app.state.llm.aclose()


app = FastAPI(lifespan=lifespan, docs_url=None, redoc_url=None, openapi_url=None)


@app.get("/healthz", status_code=204)
async def healthz() -> None: ...


def signed_by_twilio(ws: WebSocket) -> bool:
    s = settings()
    if s.twilio_mode == "fake":
        return True
    signature = ws.headers.get("x-twilio-signature", "")
    return RequestValidator(s.twilio_auth_token).validate(s.relay_url, {}, signature)


@app.websocket("/relay")
async def relay(ws: WebSocket) -> None:
    if not signed_by_twilio(ws):
        await ws.close(1008)
        return
    await ws.accept()
    try:
        session = await open_session(ws)
    except WebSocketDisconnect:
        return
    except (httpx.HTTPError, TimeoutError, ValueError) as e:
        log.warning("refused call: %r", e)
        await ws.close(1008)
        return

    code = 1000
    try:
        while True:
            await session.on_message(await ws.receive_json())
    except WebSocketDisconnect as e:
        code = e.code
    except Exception:
        log.exception("relay failed")
        code = 1011
        await ws.close(code)

    key = session.ctx.investigation_id
    if code in RETRIED and not session.ended:
        await session.pause()
        waiting[key] = asyncio.create_task(finish_unless_back(session))
        return
    await close_session(session)


async def open_session(ws: WebSocket) -> Session:
    setup: dict[str, Any] = await asyncio.wait_for(ws.receive_json(), 10)
    token = (setup.get("customParameters") or {}).get("token")
    if setup.get("type") != "setup" or not token or not setup.get("callSid"):
        raise ValueError("first message was not a usable setup")
    ctx = await ws.app.state.backend.connect(token, setup["callSid"])

    if timer := waiting.pop(ctx.investigation_id, None):
        timer.cancel()
    # Same process: memory is richer than the stored transcript, so keep using it.
    if (old := sessions.get(ctx.investigation_id)) and not old.ended:
        await old.pause()
        old.resume(ws.send_json)
        return old
    session = Session(
        ctx, ws.app.state.backend, ws.app.state.llm, ws.send_json, settings().silence_seconds
    )
    sessions[ctx.investigation_id] = session
    return session


async def finish_unless_back(session: Session) -> None:
    await asyncio.sleep(settings().reconnect_grace_seconds)
    waiting.pop(session.ctx.investigation_id, None)
    await close_session(session, "connection_lost")


async def close_session(session: Session, reason: str | None = None) -> None:
    await session.finish(reason)
    if sessions.get(session.ctx.investigation_id) is session:
        del sessions[session.ctx.investigation_id]
