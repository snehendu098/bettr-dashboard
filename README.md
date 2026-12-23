# bettr

bettr calls insurance companies to find out why a hospital claim is unpaid, then tells the billing
team what to do next.

**Status: in development.** See [docs/progress.md](docs/progress.md) for what works today. All
patients, claims, hospitals and insurers are made up.

## Run it locally

Needs Docker, Go 1.26+, [uv](https://docs.astral.sh/uv/) and [Bun](https://bun.sh).

```bash
cd main
cp .env.example .env   # fill in AGENT_SECRET, HASH_KEY, RCM_SECRET and LLM_API_KEY
make db
(cd client && bun install)
```

Then run each of these in its own terminal: `make server`, `make rcm`, `make payer`, `make agent`, `make client`.
Open http://localhost:3000/demo. Workflows are visible at http://localhost:8233.

### Without a phone

`TWILIO_MODE=fake` needs no Twilio account. Start a call with code `000000`, copy
`simulator_token` from the server log, and answer in a terminal:

```bash
cd main/agent && uv run python -m bettr_agent.simulate TOKEN
```

### With real calls

You need an upgraded Twilio account with ConversationRelay turned on, a voice number, a Verify
service, and a public HTTPS address. Send `/relay` to the agent (port 8000) and `/twilio/*` to the
server (port 8080). Fill in the live section of `.env` and set `TWILIO_MODE=live`.

## Tests

```bash
cd main
make check test
make db e2e     # real services and databases; model and phone are stubbed
```
