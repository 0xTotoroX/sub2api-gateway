# Local Router Deployment

This Compose project builds only the protocol router. It joins the existing
`sub2api_sub2api-network` network and reaches Sub2API at
`http://sub2api:8080`; it does not create, restart, or migrate the existing
Sub2API, PostgreSQL, or Redis services.

The router is exposed only at `127.0.0.1:4000`.

## Prepare

```bash
cd deploy
cp .env.example .env
chmod 600 .env
```

Replace every `REPLACE_*` value in `.env`. Keep router and provider keys
separate so one route can be revoked without rotating the others. Compose loads
the versioned `/app/router.json` bundled into the gateway image, so the exact
model whitelist stays a single routing-policy source.

The host `.env` uses `ROUTER_TOKEN`, which is also the value entered in CC
Switch. Compose maps it to the process-level `GATEWAY_ROUTER_TOKEN`; the five
`SUB2API_KEY_*` values remain internal to the Gateway container.

Confirm the external network exists, then validate the rendered Compose model
without printing expanded secrets:

```bash
docker network inspect sub2api_sub2api-network >/dev/null
docker compose --env-file .env -f docker-compose.yml config --quiet
```

## Start

```bash
docker compose --env-file .env -f docker-compose.yml build --pull
docker compose --env-file .env -f docker-compose.yml up -d
docker compose --env-file .env -f docker-compose.yml ps
```

Check the unauthenticated health snapshot and its readiness field:

```bash
curl --fail --silent --show-error http://127.0.0.1:4000/health |
  jq -e '.ready == true'
```

The container healthcheck enforces `ready=true`. A listening process with no
routable cached model therefore remains unready. A single disabled or rejected
Group can make `/health.status` become `degraded` while the container remains
healthy as long as another cached model is routable.

Open the embedded operations dashboard at:

```text
http://127.0.0.1:4000/admin
```

The dashboard shows group/catalog/model state and the latest 200 proxy request
summaries without request content or Sub2API group keys. Read-only status does
not require a token, and manual directory refresh is protected by a same-origin
dashboard POST instead of a token prompt. The CC Switch panel displays the
Gateway `ROUTER_TOKEN` masked by default, can copy it, and can add a new disabled
provider through `ccswitch://v1/import`; the token stays in page memory and all
client-config responses use `Cache-Control: no-store`. The import does not carry
the full model catalog, so fetch and save models in CC Switch afterwards.

Group IDs and model whitelists remain static in `../gateway/router.json`. A
directory refresh queries only the configured Groups; it does not discover new
Sub2API Groups or remove deleted ones. Change routing policy in `router.json` and
rebuild/restart the container. The current service has one shared Sub2API
upstream and does not yet attach independent CPA/CLIProxyAPI-style upstreams per
Group.

A complete HTTP 2xx sample is shown as recently usable for 60 minutes; older
successes are retained as history but marked for retest.

Measure the authenticated model path and streaming time to first token without
printing response content:

```bash
read -rs API_TOKEN # enter the value of ROUTER_TOKEN
export API_TOKEN
BASE_URL=http://127.0.0.1:4000 \
  MODEL=deepseek-v4-flash \
  ../scripts/measure_ttft.sh
unset API_TOKEN
```

## Operate

```bash
docker compose --env-file .env -f docker-compose.yml logs --tail=100 router
docker compose --env-file .env -f docker-compose.yml down
```

`down` removes only this Compose project's router container and network
attachment. The external Sub2API network and its services remain intact.
