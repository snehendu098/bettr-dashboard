.PHONY: db server rcm payer agent client check test e2e

db:
	docker compose up -d --wait
	docker compose exec -T postgres createdb -U postgres rcm 2>/dev/null || true
server:
	cd server && set -a && . ../.env && go run ./cmd/bettr
rcm:
	cd server && set -a && . ../.env && go run ./cmd/rcm
payer:
	cd server && go run ./cmd/payer
agent:
	cd agent && set -a && . ../.env && uv run uvicorn bettr_agent.main:app --port 8000
client:
	cd client && bun run dev

check:
	cd server && test -z "$$(gofmt -l .)" && go vet ./...
	cd agent && uv run ruff format --check . ../e2e && uv run ruff check . ../e2e && uv run pyright src
	cd client && bun run typecheck && bun run lint
test:
	cd server && go test ./...
	cd agent && uv run pytest -q
# Needs `make db`.
e2e:
	cd e2e && uv run --project ../agent pytest -q -p no:cacheprovider -o asyncio_mode=auto
