# Sub2API Gateway

This local Gateway aggregates multiple Sub2API Group catalogs into one guarded,
OpenAI-compatible catalog for CC Switch. Inference requests travel in the
opposite direction and select a Sub2API Group key from the live upstream model cache, with optional seed preferences.

Inference accepts any model present in an enabled group's upstream `/v1/models` cache. `group.Models` is only a seed/preference list. Publish switches affect the public catalog and CC Switch, not direct proxy admission.
It never discovers Groups or credentials; operators provide the shared upstream
URL and each configured Group key.

```text
Catalog: Sub2API Groups -> Sub2API Gateway -> CC Switch
Request: CC Switch/Codex -> Sub2API Gateway -> Sub2API Group (cache-routed)
```

## Layout

```text
gateway/
├── Dockerfile           # multi-stage static build for local Compose
├── .dockerignore        # excludes credentials and build artifacts
├── admin.go              # redacted Admin API and route preview
├── admin_test.go         # Admin state, auth, and embedded-Web tests
├── config.go             # JSON and environment configuration
├── gateway.go            # routing, model cache, proxy, and admin refresh
├── main.go               # HTTP server lifecycle
├── output_limit.go       # self-updating per-model output-token limit catalog
├── output_limit_test.go  # catalog parsing, fallback, and hot-reload tests
├── request_filter.go     # Anthropic-specific request compatibility filter
├── request_store.go      # bounded in-memory request summaries
├── settings.go           # private runtime upstream/key persistence
├── settings_test.go      # settings precedence, permissions, and API regressions
├── state.go              # persistent Group and model publishing state
├── state_test.go         # persistence, control, and restart regressions
├── web_embed.go          # embedded Admin static-file boundary
├── web/                  # dependency-free dashboard, local Lucide subset, and project mark
├── gateway_test.go       # proxy and cache regression tests
├── output_limit_proxy_test.go # end-to-end forwarded-body limit tests
├── request_filter_test.go # request filter regression tests
└── router.json           # non-secret group seeds and routing preferences
```

`output_limit.go` owns the per-model output ceiling. It reads only the model
catalog that Sub2API already syncs from its upstream price repository, so a new
Anthropic model needs no code change. `gateway.go` owns the data path. `config.go` owns model-to-group policy and
startup secret resolution. `settings.go` owns runtime upstream/key persistence,
while `state.go` owns the persisted publication projection. `admin.go` builds
redacted snapshots and applies same-origin control changes,
while `request_store.go` keeps at most 200 summaries in process memory.
The boundary is deliberate: routing never reads local databases or live service
files. The Web layer never receives request bodies or saved Sub2API group keys;
local-only client-config endpoint exposes only the Gateway token after a
same-origin dashboard POST so it can be copied into CC Switch.

## Configuration

`GATEWAY_CONFIG` optionally points to a JSON file. Without it, the service loads
`router.json` from its working directory, then falls back to built-in defaults.
Direct runs listen on `127.0.0.1:4000` and forward to
`http://127.0.0.1:8080`; Compose overrides the container listener to `:4000`
while publishing only the host loopback address.

Environment overrides:

```text
GATEWAY_LISTEN_ADDR
GATEWAY_UPSTREAM_URL
GATEWAY_STATE_PATH
GATEWAY_SETTINGS_PATH
GATEWAY_ROUTER_TOKEN
ROUTER_TOKEN                  # local compatibility alias
GATEWAY_MODEL_CACHE_TTL_SECONDS
GATEWAY_MODEL_FETCH_TIMEOUT_SECONDS
GATEWAY_MODEL_CACHE_RETENTION_SECONDS
GATEWAY_MODEL_PRICING_PATH                    # read-only model catalog for output ceilings
GATEWAY_ANTHROPIC_FALLBACK_MAX_OUTPUT_TOKENS  # ceiling used when the catalog lacks the model
SUB2API_KEY_GPT
SUB2API_KEY_CLAUDE
SUB2API_KEY_GROK
SUB2API_KEY_DEEPSEEK
SUB2API_KEY_GEMINI
```

The Admin page can persist `upstream_url` and per-Group keys to
`GATEWAY_SETTINGS_PATH`. Runtime settings override environment values, are
atomically replaced with mode `0600`, and survive container recreation through
the state volume. Saved Group keys are never returned by `GET /admin/api/settings`;
the response contains only `key_configured` and `key_source`. Blank key inputs
retain the current value, while an explicit clear control stores an empty
override. Health and refresh responses likewise report only whether a group key
is configured. The Gateway token is returned only by the local
`POST /admin/api/client-config` dashboard endpoint with `Cache-Control: no-store`;
it is never included in overview, health, request history, or logs.

Groups are not discovered from Sub2API. `router.json` is the routing-policy source
for group IDs, key environment names, platforms, display names, and optional model
seeds. Refreshing the catalog queries configured groups and does
not add, remove, or rename groups after Sub2API changes. Update `router.json` and
restart/rebuild the service when routing policy changes.

`max_body_bytes` applies only to inference proxy requests. `0`, the default and
live setting, means the Gateway imposes no request-body size limit; a positive
value enables an explicit local cap. Admin control endpoints keep their separate
small limits because their schemas are fixed. Inference bodies are still buffered
in memory so the Gateway can read `model` for routing and apply the scoped
Anthropic compatibility filter; final protocol and context limits belong to
Sub2API and the selected upstream.

Publishing control is deliberately separate from routing policy. `router.json`
defines everything the Gateway knows; the state file defines which known Groups
and models are exposed to clients. On the first start all configured routes are
enabled. Once a state file exists, newly added Groups or models start disabled
until explicitly published from the dashboard. Unknown IDs in the state file
fail startup instead of silently changing routing behavior.

Disabling a Group stops its `/v1/models` fetches, removes all of its models from
the public catalog, and excludes it from health/degraded calculations. Disabling
a model removes only that model. Direct requests to disabled routes return HTTP
503 with `group_disabled` or `model_disabled`; the Admin page continues to show
them so they can be restored.

The current configuration has one shared Sub2API upstream. A CPA/CLIProxyAPI or
other OpenAI-compatible service is not a drop-in group today because each group
does not yet own an independent upstream URL, adapter, and group-header policy.

## Docker Deployment

The live service is started by `../deploy/docker-compose.yml`. It publishes only
`127.0.0.1:4000`, joins the external network
`sub2api_sub2api-network`, and overrides the container-side upstream to
`http://sub2api:8080`. The Compose deployment mounts the `router-state` named
volume at `/var/lib/sub2api-router` and writes `group-state.json` plus
`settings.json` there with mode `0600`. Container restart and recreation
therefore preserve publication controls and Web-managed upstream settings.

The client-facing `ROUTER_TOKEN` remains in `../deploy/.env`, which must stay
mode `600`. Group keys may come from the same file or the Web settings store.
CC Switch receives only the Gateway token stored as `ROUTER_TOKEN`; the five group
keys never leave the Gateway runtime or appear in an Admin response.

## Endpoints

- `GET /health`: redacted runtime and cache state; `ready=true` requires at
  least one currently routable cached model. The container healthcheck requires
  only a successful HTTP response so first-time setup remains reachable; routing
  readiness stays visible in the response and Admin page.
- `GET /v1/models`: authenticated cached union of upstream model lists
  filtered by per-group/per-model publish switches.
- `POST /v1/responses`: authenticated model-selected proxy with upstream
  authorization.
- `POST /v1/chat/completions`: authenticated model-selected proxy with upstream
  authorization.
- `GET /`: redirects exactly to `/admin`; unknown paths remain 404.
- `GET /admin`: embedded local operations dashboard.
- `GET /admin/api/overview`: redacted configuration, catalog, group, and route
  snapshot; does not trigger an upstream refresh.
- `GET /admin/api/requests`: newest-first in-memory request summaries; accepts a
  `limit` from 1 to 200.
- `POST /admin/api/resolve`: same-origin exact-route preview for Responses or
  Chat Completions.
- `POST /admin/api/refresh`: same-origin dashboard refresh; no bearer token is
  requested from the user.
- `POST /admin/api/groups/{id}/enabled`: same-origin Group publishing switch.
- `POST /admin/api/models/enabled`: same-origin per-model publishing switch.
- `POST /admin/api/client-config`: same-origin, no-store CC Switch settings,
  including the Gateway token for local display/copy.
- `GET /admin/api/settings`: redacted current upstream and Group-key sources.
- `POST /admin/api/settings`: same-origin runtime settings update followed by a
  model-catalog refresh; saved Group key values are never echoed.
- `POST /admin/refresh`: reload configuration and force the model cache to
  refresh; requires `Authorization: Bearer $GATEWAY_ROUTER_TOKEN`.

Request bodies and paths are forwarded byte-for-byte except that
`POST /v1/responses` requests routed to Anthropic groups drop hosted search
tools unsupported by the configured Claude upstream; ordinary function tools
and all Chat Completions requests remain intact. SSE responses are flushed as
chunks arrive; logs include `group`, `model`, `status`, `ttfb_ms`, `ttft_ms`,
and `total_ms` without request content or credentials. Timers start after
Gateway authentication and before the request body is read. An SSE
`response.completed` or `[DONE]` frame is terminal, so a client cancellation
after that frame remains a completed request; interruption before a terminal
frame remains an error. A failed group retains its last successful model
directory for 24 hours.

## Web Dashboard

Open `http://127.0.0.1:4000/admin` (the root URL redirects there). The dashboard
uses a compact Grok/X-inspired monochrome hierarchy with light/dark themes and honors
`prefers-reduced-motion`, `prefers-reduced-transparency`, and
`prefers-contrast`. It separates four facts that must not be collapsed into one
health flag:

1. `key_configured`: the group credential is loaded.
2. `directory_fetch_ok`: the latest `/v1/models` request succeeded.
3. `cached_available`: a current or retained catalog can route the model.
4. `last_request`: an observed proxy request and its status/TTFB/TTFT/total.

The Overview renders the catalog flow as `Sub2API Groups -> Sub2API Gateway -> CC
Switch` from the same redacted payload. Inference requests still travel from CC
Switch through the Gateway to the exactly mapped Group. Each Group node remains
visible when disabled and opens
the corresponding filtered model view when selected. `web/icons.js` is the only
interface-icon source: it embeds a pinned Lucide node subset locally, with no CDN,
package runtime, emoji, or extra build step. The custom TTFT SVG remains a data
chart rather than an interface icon.

`catalog_state=retained` means the latest directory request failed while a
previous successful catalog is still inside the 24-hour retention window. A
model can therefore be configured and discovered without having a recent
successful inference sample.

The route table labels only a model with a complete HTTP 2xx response observed
within the last 60 minutes as `实测可用`. An older success becomes
`历史通过 · 待复测` and enters the attention filter. A configured and discovered
model without an observed inference is `待实测`; a missing key, unavailable
cache, or missing catalog entry is `不可发布`. Directory discovery is never
presented as inference success.

Overview and redacted request summaries are read-only. Dashboard POSTs for route
preview, directory refresh, settings, and client configuration require both the exact page
origin and the `X-Gateway-Admin: dashboard` marker. The Web refresh action does
not ask for a token. The CC Switch panel loads the router token into page memory,
keeps it masked by default, and provides show/hide and copy controls; it is not
stored in `sessionStorage` or another browser store. Admin responses disable
caching, framing, cross-origin script loading, and referrer leakage. The settings
form accepts the Sub2API Base URL visible from the Gateway container and one key
per static Group; it never scans ports or creates Groups from upstream data.

The panel can open a `ccswitch://v1/import` deep link that adds a new, disabled
Codex provider instead of replacing or activating an existing provider. The deep
link carries the endpoint, router token, default model, and Responses format. It
does not carry the full `modelCatalog`; fetch and save the Gateway model list in
CC Switch after importing.

The Group cards and model rows include publishing switches. A disabled Group is
shown as intentionally hidden rather than failed, is not probed during refresh,
and does not make health degraded. Model switches remain visible while the Group
is off, so the intended model subset is ready when the Group is re-enabled. After
any switch change, use **Fetch Models -> Save** in CC Switch to persist the new
client catalog.

Each Group label uses `#<id>` for the Sub2API Group ID sent upstream in
`X-Gateway-Group-ID`. A failed directory refresh such as HTTP 401 is shown as an
upstream rejection; when a prior successful catalog is still retained, the group
can remain routable while the page clearly marks that the catalog is cached.

Request summaries are process-local and bounded to 200 entries and 512 bytes
per model ID. A container restart clears them. Each entry contains only
timestamp, request ID, endpoint,
model, group identity, upstream status, streaming flag, TTFB, visible-text TTFT,
total time, request-body byte count, and classified error metadata. It never
stores request or response content, Authorization, or Group keys.

Every inference failure is classified by `error_source`, `error_phase`, and
`error_code`. Gateway-generated errors also return those values through
`X-Gateway-Error-Source`, `X-Gateway-Error-Phase`, and
`X-Gateway-Error-Code`, with `error.code` in the OpenAI-compatible JSON body.
Non-2xx responses received from Sub2API keep their original body and are marked
`upstream / upstream_response`; connection and stream-copy failures are marked
`transport`. The same `X-Request-ID` is forwarded into Sub2API and restored on
the client response, so one ID correlates the Codex error, Gateway request
history, Gateway logs, and Sub2API logs.

### Anthropic hosted-search compatibility

Codex Responses requests normally include `{"type":"web_search"}`. Sub2API
converts that entry to Anthropic's hosted `web_search_20250305` tool, but the
current Claude upstream rejects that hosted tool with HTTP 422. The same full
request succeeds when the search entry is absent.

For `POST /v1/responses` routed to a group whose platform is `anthropic`, the
Gateway removes tools whose exact type is `web_search`,
`web_search_20250305`, or `google_search`. Other tools keep their order and
content. If no tools remain, both `tools` and `tool_choice` are removed; if
`tool_choice` targets a removed search tool, only that choice is removed. A
valid choice for a retained function remains intact.

This exception is endpoint- and platform-scoped. GPT, Grok, and DeepSeek
request bodies are unchanged, ordinary Claude function or namespace tools are
preserved, and Chat Completions requests are forwarded byte-for-byte.

### Anthropic output-token ceiling

Anthropic requires `max_tokens` on every request, but Codex CLI never sends
`max_output_tokens`. Sub2API therefore substitutes its own conservative default.
When that default falls below the model's real ceiling, long answers stop
mid-stream with `incomplete_details.reason = max_output_tokens`, and the client
reports a stream disconnect and retries the same doomed request.

For `POST /v1/responses` routed to an `anthropic` platform group, the Gateway
resolves the model's ceiling and fills the field when it is absent or `null`,
and clamps values above the ceiling so the upstream does not reject the whole
request. A value already within range is forwarded unchanged.

Ceilings come from the model catalog Sub2API refreshes on its own schedule,
read-only at `GATEWAY_MODEL_PRICING_PATH`. There is no per-model table in this
repository: a newly published model is picked up as soon as that catalog lists
it. Models missing from the catalog, or an unreadable catalog, fall back to
`4096` — the smallest ceiling among listed Claude models — so availability is
never traded for a guess. Non-Anthropic platforms and Chat Completions are
untouched.

## Run

```sh
cd gateway
go test ./...
GATEWAY_CONFIG=router.json go run .
```

The routing file contains no credentials. Set group keys and the router token in
the environment before starting the service.

For the live Compose service:

```sh
ROUTER_ROOT=/Users/Totoro/Documents/Codex/2026-07-19/cc-stitch-deepseek-sub2api
test "$(stat -f '%Lp' "$ROUTER_ROOT/deploy/.env")" = 600
docker compose --env-file "$ROUTER_ROOT/deploy/.env" \
  -f "$ROUTER_ROOT/deploy/docker-compose.yml" up -d --build
curl --noproxy '*' -fsS http://127.0.0.1:4000/health | jq '{
  status, ready, upstream_url,
  model_count:.model_cache.model_count,
  groups:[.groups[] | {id,name,available,cached_models}]
}'
```

## Live Snapshot

Verified on 2026-07-22 at 12:06 CST:

- Sub2API Compose and the running binary are both on
  `weishaw/sub2api:0.1.162`
  (`27f094e0960ebd8e52de7ff7e763c6fec2ff4057`); the container is healthy.
- The Gateway runs as `sub2api-model-router:0.4.0`, is bound only to
  `127.0.0.1:4000`, is attached to `sub2api_sub2api-network`, and is
  container-healthy. Its publication state lives in the
  `sub2api-model-router_router-state` named volume.
- `router.json` defines five static routes: GPT `#12`, Claude `#13`, Grok `#14`,
  DeepSeek `#15`, and Gemini `#16`. Refresh updates only those configured
  routes; it does not discover Sub2API Groups.
- Claude `#13` is intentionally disabled at the Gateway publication layer. It is
  omitted from catalog refresh, the public model list, and health/degraded
  calculations.
- Gemini `#16` publishes only `gemini-3.5-flash`; the other configured Gemini
  models remain visible in Admin but are hidden from clients.
- DeepSeek `#15` remains enabled, but Sub2API currently returns HTTP 200 with an
  empty model directory. Its only account (`5440`) is active but
  `schedulable=false`, and Group 15 has no `channel_groups` association. This is
  an upstream-capacity state rather than a Gateway authentication failure.
- The authenticated directory currently contains 15 models: 13 GPT, 0 Claude,
  1 Grok, 0 DeepSeek, and 1 Gemini. The Gateway is therefore
  `status=degraded`, `ready=true`.
- Both `docker compose restart` and `up -d --force-recreate` preserve the Claude
  and Gemini switches. The state file is atomically written with mode `0600`.

The TTFT values below are a historical `0.2.1` baseline captured before Claude
was disabled and before Gemini was added. A four-model streaming smoke recorded
visible-text TTFT of 1600 ms for GPT, 2610 ms for Claude, 6882 ms for Grok, and
936 ms for DeepSeek; the same requests measured externally at 1641 ms, 2624 ms,
6897 ms, and 948 ms respectively. A fresh request from the Codex binary bundled
with ChatGPT `0.145.0-alpha.18`, with no search override, completed with exit 0
and output `OK`; Gateway group 13 returned HTTP 200 with TTFB 5478 ms and TTFT
5574 ms. These measurements describe that earlier test window, not the current
Claude-disabled runtime.
