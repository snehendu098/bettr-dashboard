"""Play the insurance representative in a terminal, with no phone involved.

Run the server and agent with TWILIO_MODE=fake, start a call from the demo page (code 000000),
then pass the simulator_token from the server log:

    uv run python -m bettr_agent.simulate TOKEN
"""

import asyncio
import json
import os
import sys

from websockets.asyncio.client import connect


async def main(token: str) -> None:
    async with connect(os.environ.get("SIMULATE_URL", "ws://localhost:8000/relay")) as ws:
        call = f"SIM{os.getpid()}"
        setup = {"type": "setup", "callSid": call, "customParameters": {"token": token}}
        await ws.send(json.dumps(setup))

        async def listen() -> None:
            async for raw in ws:
                msg = json.loads(raw)
                if msg["type"] == "end":
                    print("\n[agent hung up]")
                    os._exit(0)  # input() cannot be cancelled
                print(msg.get("token", ""), end="\n> " if msg.get("last") else "", flush=True)

        listener = asyncio.create_task(listen())
        print("Connected. Type what you say. Ctrl-D hangs up.")
        while text := await asyncio.to_thread(sys.stdin.readline):
            await ws.send(json.dumps({"type": "prompt", "voicePrompt": text, "last": True}))
        listener.cancel()


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    asyncio.run(main(sys.argv[1]))
