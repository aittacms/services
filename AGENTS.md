# AGENTS.md

Repository rules and invariants for AI agents working in `github.com/aittacms/services`.

## Architecture Boundaries

- **Compiler-enforced isolation**: Keep every microservice implementation under `services/<domain>-api/internal/`. Cross-service Go imports are forbidden; communicate only via HTTP/OpenAPI or gRPC/proto.
- **Database-per-service**: Each service owns its PostgreSQL tables/schemas and `services/<domain>-api/migrations/`. Never share database repositories.
- **External shared library**: Cross-cutting Go packages (`apiresponse`, `apperror`, `cors`, `idempotency`, `idgen`, `tracing`) live in `github.com/aittacms/apikit`. Do **not** recreate `pkg/apikit/` inside this repository.
- **Single contract source of truth**: `contracts/api-contract/contract.json` and `protocol.json` are canonical. `contracts/contract_sync_test.go` enforces alignment with `github.com/aittacms/apikit`.

## Routing, Resource Paths & CORS

- **Single route prefix**: Every microservice MUST expose **all** external HTTP routes (control plane, health/readiness probes, OpenAPI/Swagger, MCP, and built-in local data plane) under `/v1/<domain>/*` so Cloudflare Tunnel requires only one prefix rule per service.
- **Root-relative paths**: Same-origin hosted resources (e.g. local storage `/v1/media/files/...`, `/v1/media/objects/...`) MUST return root-relative absolute paths starting with `/`. Never hardcode or guess deployment `Host`/`Proto` from request headers. External cloud storage (COS/OSS/R2) returns full `https://` URLs.
- **CORS default-off**: Multi-frontend control-plane traffic should default to frontend same-origin proxy/BFF (leaving `MEDIA_CORS_ALLOWEDORIGINS` empty) so API keys stay server-side and the backend stays decoupled from frontend origins. Use `github.com/aittacms/apikit/cors` only when direct browser access is explicitly required.

## Secrets & Deployment Hygiene

- **Never commit `.env` files**. Only commit `.env.example` templates.
- Whenever adding, removing, or renaming an environment variable in `deploy/compose.yml` or `services/<name>/docker-compose.yml`, update the corresponding `.env.example` in the same change.
- Do not add speculative TLS or loopback restrictions that break Cloudflare Tunnel or Docker internal networking.

## Required Verification

Before finishing changes, run:

```bash
make build
make check            # go vet ./... + go test -race ./... + openapi-check
MEDIA_POSTGRES_DSN="postgres://user:pass@localhost:5432/media?sslmode=disable" CLOUDFLARE_TUNNEL_TOKEN="dummy-token" make compose-config
```

Read `docs/backend-development.md` and `docs/data-design.md` for naming and schema rules.

## go-zero

For go-zero work, first read `.ai-context/go-zero/00-instructions.md` from the
project root. Follow its task-specific references to `workflows.md`, `tools.md`,
and `patterns.md` inside `.ai-context/go-zero/`.

For detailed references, read `.ai-context/zero-skills/SKILL.md` and the relevant
reference files when needed. Preserve this project's existing conventions.
