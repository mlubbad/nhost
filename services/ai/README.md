# Nhost AI

The Nhost AI service adds auto-embeddings and multi-provider agents to the Nhost stack.

## Features

### Auto-embeddings

Auto-embeddings keep vector columns synchronized with source data. Each configuration specifies the source schema and table, the destination vector column, a declared embedding provider, model, and dimensions, and GraphQL operations used to read pending rows and persist generated vectors.

The service deploys permission-aware GraphQL functions for natural-language and similarity search.

Configure embedding providers independently of agents with `EMBEDDING_PROVIDERS`
(or `--embedding-providers`), for example:

```sh
export EMBEDDING_PROVIDERS='[{"name":"openai","type":"openai_embeddings","configuration":{"base_url":"https://api.openai.com/v1","headers":{"Authorization":"Bearer <your-key>"}}}]'
```

Types are `openai_embeddings` (including local OpenAI-compatible servers),
`voyage_embeddings`, and `google_gemini_embeddings`. Registry names are operator-defined.
Each configuration's `provider` selects one declaration; models remain row-specific.
Only declared endpoints and headers are used; redirects are refused.

The deprecated `OPENAI_API_KEY` / `--openai-key` and `OPENAI_ORG` / `--openai-org`
remain **auto-embeddings only**. A nonempty legacy key synthesizes `openai` at
`https://api.openai.com/v1` when no declaration is named `openai`. An explicit
`openai` wins and the ignored key is reported in a warning. There is no legacy
base-URL override. The dev compose key defaults to empty to avoid external calls.

Search functions call `POST /v1/webhooks/generate-embeddings` with
`{"configuration_id":"<configuration-uuid>","query":"search text"}` and the
`X-AI-Webhook-Secret` header. Responses are `{"embeddings":[...]}` or
`{"error":"sanitized message"}`. Provider/model/dimensions are loaded from the row;
callers cannot select a different embedding space.

**Upgrade:** replace all replicas together and back up the database first.
Startup redeploys search functions; old `{query,model}` requests receive an explicit
400 until redeployment. Backfilled rows use provider `openai`: declare that name,
keep `OPENAI_API_KEY`, or update the rows. Re-embed existing vectors when changing
provider, model, or dimensions. Rolling mixed-version upgrades are unsupported.
Older images roll back migration 8 and drop provider/status columns; clean up
non-OpenAI configurations and re-embed before rollback. The down migration also
drops the configuration UPDATE event trigger, which the older image re-creates
with all columns on startup; configuration edits made in between do not fire it. Older releases may have
stored SQL containing the webhook secret in Hasura event invocation logs; treat
those historical logs as sensitive. Version-7-era rename leftovers are untagged
and are not removed automatically; untrack and drop those obsolete functions manually.

Deployment requires a declared provider, exactly one primary-key column, and a
`vector` target column whose declared size matches `dimensions`. Unsized vectors
are accepted with a warning. The target table must be tracked in Hasura.
Validation failures return 422 and store a sanitized `deploy: ` message in
`last_error`, leaving existing functions unchanged. Search reads the current
configuration row, so after a rejected edit (for example a `dimensions` value that
does not match the column) search for that configuration fails until the row is
corrected; `last_error` explains why.
A successful deployment clears `last_error`, including previous run errors.
Startup isolates failed configurations and reports them in a summary rather than
preventing the service from starting.

To recover from a validation failure:

- Changing a deployment column (`name`, `model`, `provider`, `dimensions`,
  `schema_name`, `table_name`, `column_name`, `query`, `mutation`) redeploys
  immediately. Updates that leave all of these unchanged, such as saving the row
  as is, do not trigger a redeploy.
- After fixing the target table or column itself, the worker redeploys on its
  own within about five sync periods.
- Providers are read at startup, so declaring a missing provider needs a restart,
  which redeploys every configuration.

If the service cannot read the database catalog, the webhook returns 500 and
stores `deploy: could not inspect …` (Hasura retries the event); the worker only
logs it and retries on its next tick, without changing `last_error`.

Newly deployed functions carry ownership
comments, allowing successful redeploys and deletes to remove rename leftovers
across restarts. Do not remove these comments.

### Multi-provider agents

Agents stream model responses over server-sent events and can use GraphQL, MCP, web search, and web fetch tools. Agent providers are configured only through `AGENT_PROVIDERS` or the equivalent `--agent-providers` flag.

Applications stream a message with:

```text
POST /v1/agents/sessions/:sessionID/messages
```

Pending tool calls can be approved with:

```text
POST /v1/agents/sessions/:sessionID/approve-tools
```

Both routes remain registered when no providers are configured. An authorized, resolvable session whose selected provider is unavailable receives the secret-free HTTP 400 response `provider not available`.

## Agent provider configuration

`AGENT_PROVIDERS` is a JSON array. Unset, empty, or whitespace-only values mean `[]`. Every declaration has a runtime instance `name`, an adapter `type`, and endpoint `configuration`:

```json
[
  {
    "name": "openai",
    "type": "openai_chat_completions",
    "configuration": {
      "base_url": "https://api.openai.com/v1",
      "headers": {
        "Authorization": "Bearer secret"
      }
    }
  }
]
```

A provider named `openai` exists only when this declaration is present. `OPENAI_API_KEY` and `OPENAI_ORG` remain auto-embeddings-only.

Four adapter types are available:

| Type | Base URL example | Resulting operation |
| --- | --- | --- |
| `openai_chat_completions` | `https://api.openai.com/v1` | `/v1/chat/completions` |
| `openai_responses` | `https://api.openai.com/v1` | `/v1/responses` |
| `anthropic_messages` | `https://api.anthropic.com` | `/v1/messages` |
| `google_gemini` | `https://generativelanguage.googleapis.com` | `/v1beta/models/{model}:streamGenerateContent` |

`name` is the identity stored in `ai.agents.provider`; `type` selects only the protocol adapter. Multiple names may use the same type, and each declaration gets an isolated reusable client, URL, and header set. Names contain 1–63 ASCII bytes and match `^[a-z0-9]+(?:[._-][a-z0-9]+)*$`. Adapter type names are valid instance names and no names are reserved. PostgreSQL enforces only the byte bound, Hasura exposes `provider` as `String!`, and no database table or GraphQL enum catalogs configured names.

Prefer the environment variable because process arguments can be observable. If the CLI flag is supplied, normal CLI precedence makes it override `AGENT_PROVIDERS`. The complete value is redacted from startup flag logs, and successful startup logs only a sorted name/type summary.

For Compose, export the JSON before starting the service; [`build/dev/docker/docker-compose.yaml`](build/dev/docker/docker-compose.yaml) passes it through and defaults to `[]`:

```bash
export AGENT_PROVIDERS='[{"name":"gateway.primary-test","type":"openai_chat_completions","configuration":{"base_url":"http://host.docker.internal:11434/v1"}}]'
make dev-env-up
```

The equivalent direct CLI form is supported but is less private:

```bash
ai serve --agent-providers='[{"name":"openai","type":"openai_chat_completions","configuration":{"base_url":"https://api.openai.com/v1","headers":{"Authorization":"Bearer secret"}}}]'
```

### Validation and wire behavior

- Parsing is strict and atomic. All required fields, duplicate keys, unknown fields, adapter types, names, URLs, and headers are validated before any provider is published or PostgreSQL is opened.
- `configuration.headers` may be omitted or `{}`; explicit `null` is rejected. Header values must be strings and names must be unique case-insensitively.
- Base URLs must be absolute HTTP(S) URLs with a host and without user information, query, or fragment. Trusted loopback, private-network, IPv6, and plain HTTP endpoints are allowed.
- Supply a base, not a complete operation URL. The service appends the canonical operation shown above and fixes Gemini's API version to `v1beta`.
- Common transport-owned headers and adapter SDK-owned headers are rejected. Explicit authentication headers such as `Authorization`, `x-api-key`, and `x-goog-api-key` are allowed.
- Redirects are refused so configured credentials cannot be forwarded to another location. Both OpenAI adapters and Anthropic Messages use two explicit retries.
- The adapters use only the declared endpoint and headers. Ambient SDK credentials, endpoints, Google ADC/Vertex project and location settings, and OpenAI/Anthropic environment settings cannot alter agent requests.
- Configuration and upstream errors are sanitized: raw JSON, complete configured URLs, header values, credentials, response bodies, and SDK configuration are not emitted in events or logs.

Every replica must receive an identical `AGENT_PROVIDERS` value. There is no provider discovery endpoint or cross-replica synchronization; changing declarations requires updating and restarting every replica consistently. Removing a declaration does not mutate or delete stored agents.

First-class injection through Nhost Cloud, `nhost.toml`, and `nhost dev` remains a follow-up in the external configuration surface. Raw service environment/flags and the development Compose pass-through are the supported configuration paths here.

### OpenAI Responses

Use `openai_responses` for OpenAI models served through the Responses API. The adapter is stateless: it sends the stored conversation and sets `store: false` and `include: ["reasoning.encrypted_content"]` on every request. It translates Nhost function calls and results to Responses input items. For reasoning models, encrypted reasoning items are retained with persisted tool calls and replayed during the continuation without being exposed in public SSE events. The adapter streams text, refusals, function calls, and terminal reasons through the same Nhost agent event contract as the other adapters. Before configuring a non-OpenAI target, verify that it supports the streamed Responses subset used by agents: text and refusal deltas, function calls, terminal reasons, and the required `include: ["reasoning.encrypted_content"]` request value.

```json
[
  {
    "name": "openai-responses",
    "type": "openai_responses",
    "configuration": {
      "base_url": "https://api.openai.com/v1",
      "headers": {
        "Authorization": "Bearer secret"
      }
    }
  }
]
```

### OpenAI-compatible gateways and Ollama

Use `openai_chat_completions` for OpenAI itself, OpenAI-compatible gateways, and Ollama unless the target explicitly implements the Responses API. For example, a Cloudflare AI Gateway compatible base is:

```text
https://gateway.ai.cloudflare.com/v1/{account_id}/{gateway_id}/compat
```

For local Ollama, use `http://localhost:11434/v1` when the AI binary runs on the host or `http://host.docker.internal:11434/v1` from the development container. Headers may be omitted for a zero-auth endpoint. Compatibility covers the streamed Chat Completions subset used by agents: text deltas, function tool calls, finish reasons, cancellation, and multi-turn tool execution.

## HTTP endpoints

- `GET /healthz` — service health
- `GET /v1/version` — service version
- `POST /v1/webhooks/auto-embeddings-configuration` — synchronize configuration changes
- `POST /v1/webhooks/generate-embeddings` — generate an embedding for database functions
- `POST /v1/agents/sessions/:sessionID/messages` — stream an agent response
- `POST /v1/agents/sessions/:sessionID/approve-tools` — approve pending tool calls

## Getting started

The easiest way to run the service is through Nhost. For self-hosting, use [`build/dev/docker/docker-compose.yaml`](build/dev/docker/docker-compose.yaml) as a reference. PostgreSQL needs `vector`, `http`, and `pg_jsonschema`.

## Contributing

Refer to the monorepo [contribution guide](../../CONTRIBUTING.md) and the service [development guide](DEVELOPMENT.md).

### Auto-embeddings configuration inserts

Inserts into `ai.auto_embeddings_configuration` must explicitly supply `provider`
(a nonempty string of at most 63 bytes) and `dimensions` (1–16000); neither has a
default. Existing configurations are backfilled with provider `openai` and the
vector column's declared size, or the model's default size when unavailable.
Set `provider` to a declared registry name and `dimensions` to the embedding model's output size (for example, 1536 for `text-embedding-ada-002`). Keep `name` at most 52 bytes: function names are prefixed with `ai_similar_` and PostgreSQL truncates identifiers longer than 63 bytes.
