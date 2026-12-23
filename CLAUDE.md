# bettr

Voice agent that calls insurers about unpaid hospital claims. Always write `bettr` in lowercase.

- App code lives in `main/`. Docs live outside it.
- Status and next steps: `docs/progress.md`. Design: `docs/architecture.md`. Pitfalls: `docs/lessons.md`.
- Run `make check test` from `main/` before each commit. Run `make e2e` when server or agent change.

## Rules

- Go owns business rules and data. The Python agent reaches data only through `/agent/*`.
- The LLM never picks the next workflow step. `calls.Decide` does.
- The server marks a finding confirmed only if the transcript supports it (`calls.Check`).
- `payer` holds the answers the agent must discover. Never connect it to `bettr` or the agent.
- UI: shadcn/ui for components, Magic UI and React Bits for effects only, Lucide icons.
- Synthetic data only. Never dial a real insurer. Never commit secrets: this repo is public.
- Commits: one lowercase line of two to six words. No body, no co-author.
