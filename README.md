# Sub2API Model Router

A small Go gateway that gives CC Switch and Codex one OpenAI-compatible endpoint
for models spread across multiple Sub2API groups.

```text
CC Switch / Codex -> 127.0.0.1:4000 -> Sub2API
                                      |- GPT group
                                      |- Claude group
                                      |- Grok group
                                      |- DeepSeek group
                                      `- Gemini group
```

## What it provides

- Exact model-to-group routing; no prefix guessing or cross-group fallback.
- Persistent Group and per-model publishing switches in the Web console.
- OpenAI-compatible `/v1/models`, `/v1/responses`, and
  `/v1/chat/completions` endpoints.
- Transparent HTTP/SSE forwarding with TTFB, visible-text TTFT, and total-time
  measurements.
- A local Web console at `http://127.0.0.1:4000/admin` for route visibility,
  model catalog status, request history, and CC Switch setup.
- Docker deployment bound to loopback only, with route state in a named volume.

## Repository layout

```text
gateway/   Go service, embedded Web console, configuration, and tests
deploy/    Docker Compose deployment and environment template
scripts/   Operational measurement helpers
```

Local secrets, backups, database dumps, and upstream source checkouts are
excluded from Git.

## Quick start

```sh
cp deploy/.env.example deploy/.env
chmod 600 deploy/.env
# Fill ROUTER_TOKEN and one Sub2API key per configured group.

docker compose --env-file deploy/.env -f deploy/docker-compose.yml up -d --build
curl --noproxy '*' http://127.0.0.1:4000/health
```

The Compose stack expects the external Docker network
`sub2api_sub2api-network`, reaches Sub2API at `http://sub2api:8080`, and stores
Web publishing state in the `router-state` named volume. After changing which
models are published, run **Fetch Models -> Save** in CC Switch.

See [`gateway/README.md`](gateway/README.md) for API and routing behavior, and
[`deploy/README.md`](deploy/README.md) for deployment and rollback procedures.
