# CLAUDE.md

This file provides project-specific guidance for the Nhost AI service.

## Project overview

The service is written in Go and provides two features:

- **Auto-embeddings** — generates provider-agnostic embeddings for database rows, keeps vector columns synchronized, and deploys permission-aware search functions.
- **Multi-provider agents** — streams agent responses through explicitly configured OpenAI Chat Completions, OpenAI Responses, Anthropic Messages, and Google Gemini adapter instances and supports GraphQL, MCP, web search, and web fetch tools.

## Build and development commands

The service uses the monorepo Nix flake. Run these commands from `services/ai` (or enter the shell from the repository root with `nix develop .#ai`).

```bash
make develop
make check
make build
make build-docker-image
make dev-env-up
make dev-env-up-short
make dev-env-down
make migrations-add MIGRATION_NAME=xxx
```

### Tests

```bash
go test ./...
go test -v ./path/to/package
go test -run TestName ./...
```

Tests that need PostgreSQL require the development environment. The full CI check runs linting, tests, and code-generation verification.

## Architecture

### Code generation

- **gqlgenc** (`gqlgenc.yml`) generates the Hasura client and models from `hasura/client.graphqls`. After starting a clean development environment and applying the service migrations and metadata, run `GOEXPERIMENT= go generate .` from `services/ai`. Clearing `GOEXPERIMENT` keeps generated JSON fields compatible with standard Go builds. `make check` runs the same directive and fails if generation changes tracked files. Keep the explicit `package: hasura` settings: generation removes its output files before recreating them, and package inference can otherwise select the black-box test package.
- Generate against the migrated live schema, not a schema file or stale Hasura container. Provider identity is a bounded string throughout PostgreSQL, Hasura, GraphQL, and Go; there is no provider catalog, foreign key, tracked enum table, generated enum, or provider-specific metadata reload. After migration changes, perform the documented full volume reset, verify the live schema and metadata, run generation twice to prove stability, and never hand-edit generated files.
- **mockgen** generates package-local mocks for retained boundary interfaces.

### Key packages

- `cmd/` — CLI commands, HTTP routing, auto-embeddings webhooks, and service startup.
- `agents/` — multi-provider agent orchestration, SSE streaming, approval flow, and tools.
- `agents/provider/` — strict aggregate configuration plus OpenAI Chat Completions, OpenAI Responses, Anthropic Messages, and Google Gemini adapters. Each instance owns one trusted startup endpoint and header set and never supplies auto-embedding configuration.
- `agents/tool/` — GraphQL, MCP, web search, and web fetch tools.
- `internal/providerconfig/` — shared strict declaration parsing, endpoint/header validation, credential redaction, and no-redirect HTTP clients. Callers supply their configuration-error sentinel and adapter configuration lookup; adapter-specific URL rules remain with the adapters.
- `autoai/` — auto-embeddings configuration validation, atomic function deployment, and ownership-based cleanup. `Catalog` is the consumer-side inspection boundary; `NewSQLCatalog` uses parameterized PostgreSQL catalog queries against the same database as Hasura's default source. `ValidateConfiguration` and `HasDeployedFunctions` are available to the worker through its own interface.
- `autoai/embeddings/` — background embedding synchronization.
- `autoai/embedder/` — provider-agnostic embedding registry, plain-HTTP OpenAI-compatible/Voyage/Gemini adapters, batching, response validation and retry. Errors carry fixed messages only and an error class (configuration, input, transient, canceled).
- `hasura/` — generated GraphQL client plus metadata helpers.
- `migrations/` — PostgreSQL migrations and Hasura table, relationship, and event-trigger setup.

### Request flow

1. Gin serves health/version routes, agent SSE routes, and auto-embeddings webhooks.
2. Hasura event triggers notify the service when auto-embeddings configuration changes.
3. The background synchronization process fetches pending rows through Hasura, generates vectors through the configured embedding registry, and writes results through the configured mutation.
4. Agent routes load agent/session/message data through Hasura and stream provider events to clients.

### Database

Tables live in the `ai` schema. Auto-embeddings use `auto_embeddings_configuration`; agents use `agents`, `agent_sessions`, and `agent_messages`. Provider declarations are configuration-only and are never persisted. PostgreSQL requires `vector`, `http`, and `pg_jsonschema`.

The down migrations for legacy versions 1 and 5 intentionally retain these database-global extensions. Their executable `DO` blocks and notices are frozen compatibility behavior, not placeholders for `DROP EXTENSION` statements.

`make migrations-add MIGRATION_NAME=xxx` creates empty up and down files. This leaves the strict PostgreSQL migration bundle intentionally invalid until both files contain executable SQL; implement both bodies before running or shipping the service.

Migration integration tests create and drop an isolated, cryptographically random per-run database on the server selected by `POSTGRES_CONNECTION`; the connection role must be allowed to create databases. Keep destructive migration cases in that isolated database rather than in the selected database itself.

## Code standards

- Follow the repository Go rules in `.claude/docs/go-design-rules.md`.
- Use the root `go.mod` and `vendor/`; never add service-local dependency files.
- Do not hand-edit generated files; regenerate them from their source definitions.
- Handle errors with call-site context.
- `AGENT_PROVIDERS` is the sole authority for agent-provider identity. Keep registry keys and persisted provider values as strings; do not add built-in identities, provider tables, foreign keys, or GraphQL/Go enums.
- Construct configured provider clients once in `cmd.buildAgentProviders`, store them in `provider.Registry`, and keep per-agent models request-scoped in `provider.StreamRequest`; do not add models to reusable provider clients.
- Agent adapters must use only declared endpoints and headers, refuse redirects, pin OpenAI and Anthropic retry counts explicitly, and sanitize SDK errors. Do not permit SDK ambient credentials, endpoints, backends, projects, locations, or ADC behavior to affect requests.
- Build every Google instance from a fresh explicit client config. Preserve the private sentinel-removal transport, clone requests and headers before scrubbing the generated key, and never mutate `http.DefaultTransport`.
- Before passing per-request options such as `option.WithResponseInto` to a shared `openai-go` service, clone the service's `Options` slice. The SDK appends request options and can otherwise mutate shared slice storage during concurrent streams.
- Treat `provider.ToolCall.ProviderMetadata` as opaque adapter continuation state: persist and replay it with tool calls, but never expose or log it; build SSE payloads from explicit `{id, name, arguments}` projections and never marshal `provider.ToolCall` directly.
- If a second adapter needs private continuation state, replace the tool-call carrier with a versioned, message-level provider-state envelope persisted separately from public SSE DTOs; do not add more adapter-specific state to `provider.ToolCall`.
- Prefer table-driven parallel tests and `cmp.Diff`.
- Avoid `//nolint` except for justified false positives or external types.

## Validation workflow

1. Update schemas or migrations.
2. Regenerate the Hasura client when its operations or schema change.
3. Add or update tests.
4. From the repository root run `golines -w --base-formatter=gofumpt .`.
5. From the repository root run `golangci-lint run --fix ./...`.
6. Run `go test ./services/ai/...` and `make check` when the required development services are available.

Root-wide lint also type-checks `services/storage`, whose `pkg-config`/libvips dependencies are not included in the AI dev shell. Supply those dependencies for the root gate; AI-only lint (`golangci-lint run --fix ./services/ai/...`) is useful for local iteration but does not replace it.

### Shared-stack integration tests

`internal/livetest` supplies `Connect`, `Lock`, and `SuppressedExec` for tests sharing
compose with the running AI service. Serialize across packages with the advisory
lock; use unique configuration names and target tables, suppress triggers on
insert and cleanup, and clean up deployed functions before dropping targets.
Never reset `local` or apply metadata from a test: that can re-point webhooks to
the test process. Inspect active metadata instead. Live tests use
`POSTGRES_CONNECTION`, `AI_LIVE_TEST_HASURA_URL` (default
`http://localhost:8080/v1/graphql`), and `AI_LIVE_TEST_HASURA_ADMIN_SECRET` (dev
secret by default). `AI_LIVE_TEST_REQUIRED=1` makes unavailable services fatal;
`project.nix` sets it alongside `AI_MIGRATION_TEST_DATABASE_REQUIRED=1` in CI.
Worker tests must use future `last_run` values plus an injected clock and repeat
runs inside the test; do not rely on persisted status the compose service can write.
The status-trigger test asserts event creation, not successful delivery: compose
intentionally defaults to no embedding providers, so deploy validation may reject
its `openai` fixture. Deployment behavior is asserted in-process in separate tests.

Keep `last_run`, `last_error`, `updated_at`, and `created_at` out of the
configuration event trigger's UPDATE columns. Pin every deployment-affecting
column in the metadata test. The existing trigger name is
`ai_auto_embeddings_conf_events` (the table name is truncated to 20 characters).

When adding GraphQL fragment fields, bootstrap the migrated live schema and
metadata with the still-compilable old client/router, regenerate, then add router
fragment fields and rebuild the final compose image. Building router references
before regeneration creates a compile-time dependency cycle.
Cleanup callbacks must use a bounded `context.WithoutCancel(t.Context())`:
Go cancels the test context before running cleanup, so reusing it leaks tracked
functions/tables even after a successful test body.

`EMBEDDING_PROVIDERS` is the sole embedding-provider identity contract, independent
of agents; only the deprecated legacy key can synthesize an `openai` declaration.
Search requests carry configuration id and query only. Generated search SQL never
contains provider, model, or dimensions. This is deliberate: search and the worker
both follow the configuration row, so a rejected edit fails visibly in both (with
`last_error`) instead of search silently keeping the previous settings. Reset session curl options before setting
`CURLOPT_TIMEOUT_MS` and `CURLOPT_CONNECTTIMEOUT_MS` (not seconds-based variants).
The dev PostgreSQL `http` extension 1.7 supports both `_MS` options; executable
isolated-database tests exercise them, HTTP failures, and version-7 replacement.
RunSQL errors can contain complete SQL and the webhook secret: extract only an
allowlisted error code and never log or wrap the raw error or rendered SQL.
Resolve function-drop namespaces through `pg_namespace.nspname`, not a literal cast
to `regnamespace`: the cast folds mixed-case identifiers and errors on missing
schemas instead of allowing removal to be a no-op.
SQL identifiers/literals must be quoted; select a noncolliding dollar-quote body
delimiter even when credentials or identifiers themselves contain dollar tags.

Deployment status errors carry `deploy: ` and only a successful deploy clears
those errors. Validation happens before any function replacement and rejects
names longer than 52 bytes (PostgreSQL truncates the prefixed function name). Replace both
functions and their ownership comments in one `run_sql`; tracking and leftover
cleanup must finish before clearing status. Drop by schema/name across all
signatures, and find rename leftovers by the persistent
`nhost-ai:auto_embeddings:<configuration_id>` ownership comment, not event `Old`.
DELETE also tries the event's old names for untagged historical functions and
never validates a provider or target. All catalog lookups are parameterized;
status, public errors, and logs must never contain rendered SQL or raw SQL errors.
Hasura `pg_untrack_function` reports `not-exists` for untracked functions (verified
live); tolerate exactly that code. Tracking a function returning an untracked
table reports `invalid-configuration` with `is not tracked`, not `not-supported`.

Live tests that drop a target directly through PostgreSQL must untrack that table
first: an out-of-band DROP otherwise leaves shared Hasura metadata stale and can
break unrelated metadata/RunSQL operations. Quote-heavy schema names can be
inspected by `Catalog`, but Hasura may reject exposing functions in those schemas
as invalid GraphQL identifiers; test catalog quoting without tracking them.

Root `go mod tidy` / `go mod vendor` require access to the private `github.com/nhost/be`
module; vendored builds work without that access, but dependency regeneration does not.

### Embedding worker

The worker consumes `Deployment` (validation, tagged-function lookup, and redeploy)
without importing its parent package. Configure it with `WithDatabase` and
`WithDeployment`. It lists jobs once per tick, then reloads each row under a
configuration advisory lock before checking eligibility and deployment health.
Jobs are throttled by `last_run < now - period/2` (or NULL), not run every tick.
The user query executes exactly once per attempt; batching never overwrites that
response. Inputs are marshaled in query order, split by adapter limits, and each
successful vector is mutated separately.

Worker locks use a dedicated connection and a transaction begun with
`context.WithoutCancel`; `SET LOCAL idle_in_transaction_session_timeout = 0`
keeps it alive through provider calls and detached status persistence. Rollback
and connection release happen on every exit. Worker and session locks share the
bigint advisory-key space: worker SHA-256 keys hash `ai.auto_embeddings:<id>`,
whereas session keys hash unprefixed UUIDs. Work has a two-minute deadline;
three ten-second calls plus at most forty seconds of retry waiting fit inside it.
`WithRetry` also charges elapsed call time against `MaxWait`; keep that budget
larger than one call timeout so a timed-out call can actually retry. Fake-clock
tests must advance call time as well as sleep time to catch this interaction.
Each batch shares the remaining job budget; status has a separate five seconds.

| Failure | Worker behavior |
| --- | --- |
| Configuration | Stop immediately, including singleton fallback. |
| Input | Retry the batch as singletons; record bad rows and keep going, so bad rows never block later rows. |
| Transient | Retry with bounded backoff, then stop remaining work. |
| Canceled job/deadline | Stop and persist status while still holding the lock. |
| Per-call timeout with live job | Treat as Transient, not job cancellation. |

Missing tagged functions or a retained `deploy: ` error trigger the shared deploy
path before querying. A failed worker redeploy stamps `last_run` and keeps the
`deploy: ` message; while that message remains, the worker retries at most once
every five periods instead of every tick. Catalog read failures are not verdicts:
`autoai` returns them as `inspectionError` (not `ErrInvalidConfiguration`, so the
webhook answers 500), and the worker recognizes the `InspectionFailure` marker,
logs, and retries next tick without writing status, so they never start the
backoff. Only successful deployment clears deploy errors; unchanged
validation errors are not rewritten. `last_run` is the start of the latest
attempt reaching the query step (including failed/empty queries). Run status is
NULL on complete success, otherwise a bounded fixed-text failed/unprocessed row
summary. Before writing it the worker reloads the row and keeps a `deploy: `
error written by the webhook during the job (the webhook does not take the lock).
A deploy write landing between that reload and the status write can still be lost. Status persistence uses a bounded cancellation-detached context while
holding the lock; status failures are logged and do not stop later jobs.
`TestWorkerRunLive` runs the worker against a real table; the integration-tagged
`TestWorkerLockIntegration` checks the advisory lock and is required by `make check`.
