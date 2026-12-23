# Lessons

- **uvicorn reports a lost WebSocket as close code 1005, not 1006.** The agent treated network drops
  as hangups. It now waits for a reconnect on 1005 too. If Twilio closes normal hangups without a
  code, results will arrive 25 seconds late. Check this on the first real call.
- **Groq cannot combine strict schemas with streaming or tools.** Facts are saved through tools
  during the call, and a separate request builds the final result.
- **Twilio trial accounts cannot use ConversationRelay**, and +91 numbers cannot be caller ID.
