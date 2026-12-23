# Progress

Deadline: January 25, 2027, 5 PM PT. Feature freeze: January 20.

## Working, tested without a phone or real model

- [x] Demo page, texted-code check, consent and call caps
- [x] Agent: streaming, interruptions, silence, reconnects, model fallback
- [x] Tools, evidence checks, structured result, live view
- [x] Six scenarios with separate insurer answers
- [x] Terminal simulator
- [x] Recovery workflow: approval, write-back, follow-up calls with memory, verified payment
- [x] Simulated hospital billing system with signed webhooks

## Not yet proven

- [ ] A real phone call (needs Twilio upgrade and ConversationRelay)
- [ ] Conversation quality and speed with a real model (needs Groq key)

## Next

- [ ] Evals against simulated representatives
- [ ] Inbound number for judges
- [ ] Deployment to EC2
- [ ] Landing page, dashboard, claims, action center, campaigns
