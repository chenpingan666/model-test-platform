# Development

## Prerequisites

- Go 1.23 or newer
- Docker with Compose

## Bring Up Dependencies

```sh
docker compose -f deploy/docker-compose.yml up mysql redis
```

MySQL defaults:

- Host: `127.0.0.1:3306`
- Database: `model_test_platform`
- Root password: `password`
- App user: `mtp`
- App password: `mtp_password`

Redis defaults:

- Host: `127.0.0.1:6379`
- DB: `0`

## Run Backend Locally

From `server`:

```sh
go mod download
go test ./...
go run ./cmd/migrate -direction=up
go run ./cmd/api
go run ./cmd/worker
```

The API server exposes liveness, readiness, database, Redis, adapter registry, and version metadata endpoints under both `/health/*` and `/api/v1/health/*`.

## Configuration

Environment variables are documented in `.env.example`. Important local overrides:

- `DATABASE_DSN`
- `REDIS_ADDR`
- `ENCRYPTION_KEY`
- `STORAGE_LOCAL_ROOT`
- `LOG_LEVEL`
- `TRACING_ENABLED`
- `OTEL_EXPORTER_OTLP_ENDPOINT`

Tracing is disabled by default. When enabled, spans are exported through OTLP HTTP.

The sample `ENCRYPTION_KEY` is only for local development. Production startup fails unless `ENCRYPTION_KEY` is explicitly set to a unique 32-byte value.

## Migrations

The migration command keeps applied versions in `schema_migrations`.

```sh
go run ./cmd/migrate -direction=up
go run ./cmd/migrate -direction=status
go run ./cmd/migrate -direction=down -steps=1
```

The first migration creates the domain schema and the `schema_migrations` ledger used by the migration runner.
