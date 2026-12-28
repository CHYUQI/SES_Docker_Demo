# SES_Docker_Demo

A lightweight, high-availability Simple Email Service (SES) built for Docker Compose and Docker Swarm. The system uses a minimal 4-container architecture (`frontend`, `backend`, `db`, `mq`) backed by PostgreSQL 16 and NATS JetStream, with zero Redis and zero Node build toolchain.

The full architecture, database schema, NATS contract, and all 17 HTTP API endpoints are specified in [SES_Architecture_and_API_Spec_v1.0.pdf](SES_Architecture_and_API_Spec_v1.0.pdf) (`v1.0.0-FROZEN`).

## Architecture

| Service | Image | Port | Persistence | Role |
| --- | --- | --- | --- | --- |
| `frontend` | Custom (`nginx:alpine`) | `80` | None | Static admin console (`/index.html`), public subscribe/unsubscribe page (`/subscribe.html`), and dynamic DNS reverse proxy to `backend:8080` |
| `backend` | Custom (Go + Gin) | `8080` | None | Stateless HTTP API + NATS JetStream consumer + SMTP/mock mailer (horizontally scalable across Swarm replicas) |
| `db` | `postgres:16-alpine` | `5432` | `pg_data:/var/lib/postgresql/data` | Stores `sender_accounts`, `subscribers`, `templates`, and `emails` (schema initialized idempotently by `backend` on startup) |
| `mq` | `nats:2-alpine` | `4222` / `8222` | `nats_data:/data` | NATS JetStream (`-js -sd /data -m 8222`), `EMAILS` WorkQueue stream (`emails.send`), 24h deduplication, durable consumer `ses-workers` (`MaxDeliver=3`) |

## Key Features

- **Sender Account Management**: Bind external SMTP accounts (port `465` implicit TLS, `587` STARTTLS, or plain SMTP) or `mock` senders for offline testing. Passwords are never returned in API responses or logs.
- **Decoupled Public Subscriptions**: Unauthenticated `/subscribe.html` and `/api/public/*` endpoints for topic-based subscribe/unsubscribe with idempotent upserts and random 32-char hex tokens.
- **Template Rendering**: Single-pass `{{key}}` variable substitution performed before queuing.
- **Reliable Asynchronous Delivery**: Single send and topic broadcast (including `topic="all"` with email deduplication) backed by NATS JetStream with automatic backoff retries (`5s` -> `15s` -> `failed`) and manual retry using unique `Nats-Msg-Id` headers.
- **Optional API Key Authentication**: Set `API_KEY` to protect management `/api/*` endpoints via `X-API-Key` while keeping `/healthz` and `/api/public/*` open.

## Project Structure

```text
.
├── backend/                  # Go + Gin API server, NATS JetStream worker, SMTP/mock mailer, Dockerfile
├── frontend/                 # Nginx reverse proxy config, static admin & public subscription pages, Dockerfile
├── mq/                       # NATS JetStream contract checks and standalone integration tests
├── infra/                    # AWS CDK app for the ephemeral ECS Fargate demo
├── .github/workflows/        # GHCR multi-image Docker build workflow
├── docker-compose.yml        # Local / single-host 4-container Compose setup
├── docker-stack.yml          # Docker Swarm HA deployment (backend replicas: 2)
├── .env.example              # Environment variable template
└── SES_Architecture_and_API_Spec_v1.0.pdf
```

## Quick Start

### Docker Compose

```bash
cp .env.example .env
# Edit .env and set a strong POSTGRES_PASSWORD (and optional API_KEY)
docker compose up -d --build
```

The admin console is available at `http://localhost:<FRONTEND_PORT>/` and the public subscription page at `http://localhost:<FRONTEND_PORT>/subscribe.html`.

### Docker Swarm

```bash
set -a && source .env && set +a
docker stack deploy -c docker-stack.yml ses
```

## Configuration

| Variable | Service | Required | Default | Description |
| --- | --- | --- | --- | --- |
| `PORT` | `backend` | No | `8080` | HTTP listen port |
| `DB_DSN` | `backend` | Yes | — | PostgreSQL connection string (e.g. `postgres://ses:sespass@db:5432/ses?sslmode=disable`) |
| `NATS_URL` | `backend` | Yes | — | NATS server URL (e.g. `nats://mq:4222`) |
| `API_KEY` | `backend` | No | `""` | When non-empty, requires matching `X-API-Key` header on protected `/api/*` routes |
| `POSTGRES_DB` | `db` | Yes | `ses` | PostgreSQL database name |
| `POSTGRES_USER` | `db` | Yes | `ses` | PostgreSQL username |
| `POSTGRES_PASSWORD` | `db` | Yes | — | PostgreSQL password |
| `FRONTEND_PORT` | Host | No | `80` | Host port mapped to `frontend:80` |

## HTTP API Overview

- **Public**: `GET /healthz`, `POST /api/public/subscribe`, `POST /api/public/unsubscribe`
- **Senders**: `GET /api/senders`, `POST /api/senders`, `PUT /api/senders/:id/default`, `DELETE /api/senders/:id`
- **Subscribers**: `GET /api/subscribers`, `DELETE /api/subscribers/:id`
- **Templates**: `GET /api/templates`, `POST /api/templates`, `DELETE /api/templates/:id`
- **Delivery & Stats**: `POST /api/send`, `POST /api/broadcast`, `GET /api/emails`, `POST /api/emails/:id/retry`, `GET /api/stats`

## Testing & Verification

- **Backend unit tests**:
  ```bash
  cd backend && go test -v ./...
  ```
- **MQ contract tests**:
  ```bash
  cd mq && python3 -B -m unittest discover -v
  ```
- **Live MQ contract check (after backend starts)**:
  ```bash
  python3 mq/check.py --backend <mq_container_name_or_id>
  ```

## Container Images (CI/CD)

[`.github/workflows/docker-build.yml`](.github/workflows/docker-build.yml) automatically builds and pushes images to GitHub Container Registry on pushes to `main` and `v*` tags:

- `ghcr.io/chyuqi/ses-backend`
- `ghcr.io/chyuqi/ses-frontend`
- `ghcr.io/chyuqi/ses-mq`

Pull requests run build verification without pushing images.

## AWS ECS Demo

The [`infra/`](infra/README.md) CDK app generates a single CloudFormation stack with one frontend, two backend tasks, one NATS MQ task, and one ephemeral PostgreSQL task on ECS Fargate. It uses Cloud Map for internal service discovery and does not provision EFS or RDS.

## License

See [LICENSE](LICENSE).
