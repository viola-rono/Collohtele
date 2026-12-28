# Telefam Backend (combined)

This directory contains the complete Telefam Go backend, combined into a single
buildable module. It was cloned from
<https://github.com/colloh185-commits/Collohtele.git> and repaired so that it
compiles, passes `go vet`, passes the full test suite, and builds into the
deployable server binary.

## Layout

| Path | Contents |
| --- | --- |
| `telefam/company/` | Go module `telefam.company/backend` (Go 1.22) |
| `telefam/company/cmd/server/` | Server entrypoint (`main.go`) |
| `telefam/company/internal/` | Feature packages: auth, chat, feeds, posts, stars, moderation, verification, campaigns, subscriptions, analytics, contacts, media, fingerprint, ratelimit, sms, mailer, audit, config, security |
| `telefam/company/migrations/` | SQL migrations `001`–`020` (Postgres, with row-level-security policies) |

The repository root also contains a `Dockerfile` and `railway.toml` that build
this backend and health-check `GET /healthz`.

## Build

```bash
cd backend/telefam/company
go build ./...
go vet ./...
go test ./...
go build -trimpath -ldflags='-s -w' -o telefam-backend ./cmd/server
```

## Run

```bash
TELEFAM_PORT=8080 ./telefam-backend
# or: PORT=8080 ./telefam-backend
curl http://127.0.0.1:8080/healthz   # {"ok":true}
```

Port resolution is `$TELEFAM_PORT`, then `$PORT`, then `8080`. A `.env` file is
loaded from the working directory, `../../.env`, or
`backend/telefam/company/.env` when present. See `.env.example` in this
directory for the supported variables.

## Docker / Railway

From the repository root:

```bash
docker build -t telefam-backend .
docker run --rm -p 8080:8080 telefam-backend
```

`railway.toml` points Railway at the root `Dockerfile` with healthcheck path
`/healthz`. No remote push or deployment was performed as part of combining
this backend; deploy it from your own fork/CI when ready.

## Database migrations

Apply migrations in filename order to your Postgres database, e.g. with
`psql "$DATABASE_URL" -f migrations/020_verification_tiers_applications_rls.sql`
for the newest one. Migration `020` creates the verification-tier/application
schema and its RLS policies.

> Current runtime note: the Go services keep state in memory. The migrations
> define the target Postgres schema (with RLS) but are not yet wired into the
> runtime persistence layer, so apply them when you connect the database —
> they do not take effect on their own.

## Verification service

`internal/verification` implements the `/v1/verification/*` API (overview,
badges, application start/checkout/renew, document upload, cancel, and the
payment webhook handled via the stars webhook dispatcher).

The AI document reviewer is environment-configurable
(`TELEFAM_VERIFICATION_AI_URL`, `TELEFAM_VERIFICATION_AI_KEY` or
`OPENAI_API_KEY`, `TELEFAM_VERIFICATION_AI_MODEL`). When no AI endpoint is
configured, applications safely fall back to manual review rather than being
auto-approved.

## Repairs made while combining

The cloned revision did not compile. The following were fixed:

- Implemented the missing `internal/verification` package and
  `internal/auth/verification_handlers.go` (previously an empty file), plus
  migration `020`.
- Fixed invalid references in notifications, moderation, stars, and
  subscription handlers.
- Resolved a `ServeMux` campaign-route conflict with a combined
  `GET /v1/campaigns/{seg}/{tail}` dispatcher.
- Fixed deadlocks in the campaign, subscription, and verification service
  initializers (the stars service was being ensured while holding the handler
  mutex).
- Fixed `who_can_comment="nobody"` being normalized away to `"everyone"`, so
  the comment privacy gate now actually blocks non-authors.
- Made chat receipt timestamps strictly increase so same-millisecond
  delivered updates are not filtered out of delta sync.
- Made the moderation service propagate its clock to the rate limiter, so
  advancing test/configured time also advances SMS OTP cooldowns.
- Added missing test helpers and corrected short device-fingerprint labels in
  tests (fingerprints must be 16–256 characters).
