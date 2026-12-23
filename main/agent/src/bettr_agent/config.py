from functools import cache
from typing import Literal

from pydantic import model_validator
from pydantic_settings import BaseSettings, SettingsConfigDict


class Settings(BaseSettings):
    model_config = SettingsConfigDict(env_file=".env", extra="ignore")

    twilio_mode: Literal["live", "fake"]
    twilio_auth_token: str = ""
    relay_url: str = ""
    agent_secret: str
    backend_url: str = "http://localhost:8080"

    # Any OpenAI-compatible endpoint works.
    llm_base_url: str = "https://api.groq.com/openai/v1"
    llm_api_key: str
    llm_model: str = "openai/gpt-oss-120b"
    llm_fallback_model: str = "openai/gpt-oss-20b"
    llm_first_token_seconds: float = 4

    silence_seconds: float = 20
    reconnect_grace_seconds: float = 25

    @model_validator(mode="after")
    def _live_needs_signature_settings(self) -> "Settings":
        if self.twilio_mode == "live" and not (self.twilio_auth_token and self.relay_url):
            raise ValueError("live mode needs TWILIO_AUTH_TOKEN and RELAY_URL")
        return self


@cache
def settings() -> Settings:
    return Settings()  # pyright: ignore[reportCallIssue]
