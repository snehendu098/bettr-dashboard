# Architecture

```text
browser ──> client (Next.js) ──/api──> bettr (Go) ──> Postgres
                             └─/payer─> payer (Go), holds the hidden answers
bettr <──signed webhook, write-back──> rcm (Go, own database), simulated hospital billing
bettr ──workflows──> Temporal
bettr ──Calls API──> Twilio ──phone──> representative
Twilio <──WebSocket, text──> agent (Python) ──tools, events──> bettr
agent ──> LLM (Groq, or any OpenAI-compatible API)
```

## A call

1. The judge proves they own the number with a texted code and agrees to the call.
2. `bettr` checks its caps under one lock, creates the investigation and dials. The TwiML carries a
   random token. Only its hash is stored.
3. Twilio connects to the agent. The agent trades the token for a small claim summary. The token
   then works only for that Twilio call.
4. Speech arrives as text. The agent streams model output back as it is generated.
5. On an interruption, generation stops and history is cut to what the caller heard.
6. Tools run in `bettr`, limited to this claim, and are logged.
7. After the call, one strict-schema request adds a summary and any missed facts. `bettr` checks
   each quote against the transcript, then picks the next step in code.

## A recovery case

One Temporal workflow per claim (`recovery.Recover`) runs until the claim is paid, handed to a
person or abandoned. It survives restarts.

1. Call the insurer, then file the result in the hospital's billing system.
2. If the next step needs approval, wait for a person. Approving means the hospital has done it.
3. Schedule a follow-up (3 to 30 days, by step). The next call gets notes from earlier ones.
4. Close as paid only when the billing system reports the payment. A promise on a call never counts.

- Signals only wake the workflow. It always decides from the database, so repeats are harmless.
- A call is dialed at most once. If a crash makes that unclear, the call is closed, not redialed.
- Demo cases never call on their own: the judge asks for each follow-up. They expire after 24 hours.
- Webhooks are signed, deduplicated and versioned. The sender retries from an outbox.

## Choices

| Choice | Why |
|---|---|
| ConversationRelay, not Media Streams | Twilio handles speech, turn-taking and reconnects |
| ConversationRelay, not Agent Connect | We need raw interrupt and reconnect events. Its memory is per customer; ours is per claim |
| Server-sent events, not WebSockets, for the browser | Updates flow one way, and browsers resume them on their own |
| Transcript stored as events | One log drives the live view, reconnects and evidence checks |
| No voicemail detection in the demo | It can mistake a person for a machine and hang up on a judge |

## Safeguards

- Allowed numbers: US, Canada and Indian mobiles. Costly +1 regions and premium codes are blocked.
- Caps: active calls, calls per day, per phone and per IP, and call length.
- Phone numbers and IPs are stored as keyed hashes, plus the last four digits of the phone.
- The full number is kept encrypted only while a case is open, for follow-up calls, then wiped.
- Twilio requests and sockets must carry a valid signature.
- Demo investigations are readable by anyone with their random link, and deleted after 45 days.
