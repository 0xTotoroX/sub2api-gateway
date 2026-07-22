#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DEPLOY_DIR="$ROOT_DIR/deploy"
ENV_FILE="${ENV_FILE:-$DEPLOY_DIR/.env}"
COMPOSE_FILE="$DEPLOY_DIR/docker-compose.yml"

if [[ ! -f "$ENV_FILE" ]]; then
  cp "$DEPLOY_DIR/.env.example" "$ENV_FILE"
  chmod 600 "$ENV_FILE"
  cat >&2 <<MSG
Created $ENV_FILE with mode 600.
Fill ROUTER_TOKEN and the SUB2API_KEY_* values, then run this command again.
MSG
  exit 2
fi

chmod 600 "$ENV_FILE"
if grep -Eq '(^|=)REPLACE_[^[:space:]]*' "$ENV_FILE"; then
  echo "deploy/.env still contains REPLACE_* placeholders; fill the secrets and run again." >&2
  exit 2
fi

docker network inspect sub2api_sub2api-network >/dev/null 2>&1 || {
  echo "Missing external Docker network: sub2api_sub2api-network" >&2
  echo "Start Sub2API first, then run this command again." >&2
  exit 3
}

docker volume create sub2api-model-router_router-state >/dev/null
docker compose --env-file "$ENV_FILE" -f "$COMPOSE_FILE" config --quiet
docker compose --env-file "$ENV_FILE" -f "$COMPOSE_FILE" up -d --build
docker compose --env-file "$ENV_FILE" -f "$COMPOSE_FILE" ps

for _ in {1..30}; do
  if curl --noproxy '*' --fail --silent http://127.0.0.1:4000/health |
    grep -q '"ready":true'; then
    echo "Gateway is ready: http://127.0.0.1:4000/admin"
    exit 0
  fi
  sleep 2
done

echo "Gateway did not become ready within 60 seconds; inspect logs with:" >&2
echo "  docker compose --env-file '$ENV_FILE' -f '$COMPOSE_FILE' logs --tail=100 gateway" >&2
exit 1
