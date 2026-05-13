# Model Test Platform

AI model gateway testing platform for New API compatible relays and multi-provider model services.

The platform manages providers, API keys, model catalogs, test suites, run orchestration, raw request/response records, media artifacts, exports, and operational observability. It is designed for testing chat, image, video, audio, embedding, and async task-style model APIs across different gateway or upstream provider protocols.

## Stack

- Backend: Go, GORM, MySQL, Redis Asynq, zap logging, OpenTelemetry
- Frontend: React, TypeScript, Vite, Ant Design
- Storage: local object storage by default, with S3-compatible configuration hooks
- Workflow: OpenSpec-driven design and implementation notes under `openspec/`

## Local Services

Start MySQL, Redis, API, and worker:

```sh
docker compose -f deploy/docker-compose.yml up --build
```

The API listens on `http://localhost:8080`.

Health endpoints:

```sh
curl http://localhost:8080/health/live
curl http://localhost:8080/health/ready
curl http://localhost:8080/health/db
curl http://localhost:8080/health/redis
curl http://localhost:8080/health/adapters
curl http://localhost:8080/health/version
```

## Backend Commands

Run from `server`:

```sh
go test ./...
go run ./cmd/api
go run ./cmd/worker
go run ./cmd/migrate -direction=up
go run ./cmd/migrate -direction=status
go run ./cmd/migrate -direction=down -steps=1
```

Copy `.env.example` into your shell environment or export only the variables you need to override. Defaults target local MySQL on `127.0.0.1:3306`, Redis on `127.0.0.1:6379`, and local object storage under `server/var/storage`.
