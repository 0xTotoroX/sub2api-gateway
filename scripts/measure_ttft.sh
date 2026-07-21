#!/usr/bin/env bash

set -euo pipefail

usage() {
  cat <<'EOF'
Usage:
  API_TOKEN=TOKEN scripts/measure_ttft.sh [options]

Options:
  --base-url URL   Router URL, with or without a trailing /v1
                   (default: BASE_URL or http://127.0.0.1:4000)
  --model MODEL    Model ID (default: MODEL or deepseek-v4-flash)
  --timeout SEC    Total timeout per request (default: TIMEOUT_SECONDS or 60)
  --prompt TEXT    Short test prompt (default: "Reply with exactly: pong")
  -h, --help       Show this help

Environment:
  API_TOKEN        Required bearer token. It is never printed.
  BASE_URL         Same as --base-url.
  MODEL            Same as --model.
  TIMEOUT_SECONDS  Same as --timeout.

The script checks /health, checks the authenticated /v1/models path, then
streams /v1/responses. It prints timing and status only, never model output.
EOF
}

die() {
  printf 'error: %s\n' "$*" >&2
  exit 2
}

require_command() {
  command -v "$1" >/dev/null 2>&1 || die "required command not found: $1"
}

sanitize_line() {
  tr '\r\n\t' '   ' | cut -c1-240
}

BASE_URL=${BASE_URL:-http://127.0.0.1:4000}
MODEL=${MODEL:-deepseek-v4-flash}
TIMEOUT_SECONDS=${TIMEOUT_SECONDS:-60}
PROMPT='Reply with exactly: pong'

while [ "$#" -gt 0 ]; do
  case "$1" in
    --base-url)
      [ "$#" -ge 2 ] || die "--base-url requires a value"
      BASE_URL=$2
      shift 2
      ;;
    --model)
      [ "$#" -ge 2 ] || die "--model requires a value"
      MODEL=$2
      shift 2
      ;;
    --timeout)
      [ "$#" -ge 2 ] || die "--timeout requires a value"
      TIMEOUT_SECONDS=$2
      shift 2
      ;;
    --prompt)
      [ "$#" -ge 2 ] || die "--prompt requires a value"
      PROMPT=$2
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      die "unknown option: $1"
      ;;
  esac
done

require_command curl
require_command jq
require_command python3

[ -n "${API_TOKEN:-}" ] || die "API_TOKEN is required"
[ -n "$MODEL" ] || die "MODEL must not be empty"
case "$BASE_URL" in
  http://*|https://*) ;;
  *) die "BASE_URL must start with http:// or https://" ;;
esac
case "$TIMEOUT_SECONDS" in
  ''|*[!0-9]*) die "timeout must be a positive integer" ;;
  0) die "timeout must be greater than zero" ;;
esac
case "$API_TOKEN" in
  *$'\r'*|*$'\n'*) die "API_TOKEN contains a line break" ;;
esac

BASE_URL=${BASE_URL%/}
ROOT_URL=$BASE_URL
case "$ROOT_URL" in
  */v1) ROOT_URL=${ROOT_URL%/v1} ;;
esac
CONNECT_TIMEOUT=10
if [ "$TIMEOUT_SECONDS" -lt "$CONNECT_TIMEOUT" ]; then
  CONNECT_TIMEOUT=$TIMEOUT_SECONDS
fi

# Prevent an inherited `set -x` from exposing the token while the auth header
# file is created. Curl receives only the path to this mode-600 file.
case "$-" in
  *x*) set +x ;;
esac

umask 077
TMP_ROOT=$(mktemp -d "${TMPDIR:-/tmp}/measure-ttft.XXXXXX")
AUTH_HEADER="$TMP_ROOT/auth.header"
REQUEST_BODY="$TMP_ROOT/request.json"

cleanup() {
  rm -rf "$TMP_ROOT"
}
trap cleanup EXIT HUP INT TERM

printf 'Authorization: Bearer %s\n' "$API_TOKEN" >"$AUTH_HEADER"
unset API_TOKEN

curl_metrics() {
  local label=$1
  local url=$2
  local body_file=$3
  local auth=${4:-false}
  local error_file="$TMP_ROOT/${label}.curl-error"
  local metrics
  local curl_status
  local args=(
    --silent
    --show-error
    --connect-timeout "$CONNECT_TIMEOUT"
    --max-time "$TIMEOUT_SECONDS"
    --output "$body_file"
    --write-out $'%{http_code}\t%{time_connect}\t%{time_starttransfer}\t%{time_total}'
  )

  if [ "$auth" = true ]; then
    args+=(--header "@$AUTH_HEADER")
  fi

  set +e
  metrics=$(curl "${args[@]}" "$url" 2>"$error_file")
  curl_status=$?
  set -e

  if [ "$curl_status" -ne 0 ]; then
    printf '[%s] curl_exit=%s error=%s\n' \
      "$label" \
      "$curl_status" \
      "$(sanitize_line <"$error_file")" >&2
    return 1
  fi

  local http_code connect_time ttfb total_time
  IFS=$'\t' read -r http_code connect_time ttfb total_time <<<"$metrics"
  printf '[%s] http=%s connect=%ss ttfb=%ss total=%ss\n' \
    "$label" "$http_code" "$connect_time" "$ttfb" "$total_time"

  case "$http_code" in
    2??) return 0 ;;
    *)
      printf '[%s] error=response_body_redacted\n' "$label" >&2
      return 1
      ;;
  esac
}

HEALTH_BODY="$TMP_ROOT/health.body"
MODELS_BODY="$TMP_ROOT/models.body"

curl_metrics health "$ROOT_URL/health" "$HEALTH_BODY"
HEALTH_STATUS=$(jq -r '.status // "unknown"' "$HEALTH_BODY" 2>/dev/null || printf 'unknown')
HEALTH_READY=$(jq -r '.ready // "unknown"' "$HEALTH_BODY" 2>/dev/null || printf 'unknown')
printf '[health] status=%s ready=%s\n' "$HEALTH_STATUS" "$HEALTH_READY"
curl_metrics models "$ROOT_URL/v1/models" "$MODELS_BODY" true

if ! jq -e '.data | type == "array"' "$MODELS_BODY" >/dev/null 2>&1; then
  die "/v1/models returned 2xx but not an OpenAI-compatible model list"
fi

MODEL_COUNT=$(jq '[.data[]? | select(.id | type == "string")] | length' "$MODELS_BODY")
if jq -e --arg model "$MODEL" \
  'any(.data[]?; .id == $model)' "$MODELS_BODY" >/dev/null; then
  MODEL_LISTED=yes
else
  MODEL_LISTED=no
fi
printf '[models] count=%s requested_model_listed=%s\n' "$MODEL_COUNT" "$MODEL_LISTED"

jq -n \
  --arg model "$MODEL" \
  --arg input "$PROMPT" \
  '{
    model: $model,
    input: $input,
    stream: true,
    max_output_tokens: 32
  }' >"$REQUEST_BODY"

STREAM_STATE="$TMP_ROOT/stream-state.json"
STREAM_ERROR="$TMP_ROOT/stream.curl-error"

STREAM_RUNNER=$(cat <<'PY'
import json
import subprocess
import sys
import time

auth_header = sys.argv[1]
request_body = sys.argv[2]
url = sys.argv[3]
connect_timeout = sys.argv[4]
timeout = sys.argv[5]
state_path = sys.argv[6]
error_path = sys.argv[7]
first_event_ms = None
first_token_ms = None
event_count = 0
metrics = {}
non_sse = bytearray()
started_ns = None


def elapsed_ms():
    return round((time.monotonic_ns() - started_ns) / 1_000_000, 3)


def has_text_delta(event):
    event_type = event.get("type")
    delta = event.get("delta")
    if event_type == "response.output_text.delta" and isinstance(delta, str):
        return bool(delta.strip())
    if isinstance(delta, dict):
        text = delta.get("text") or delta.get("content")
        if isinstance(text, str) and text.strip():
            return True
    choices = event.get("choices")
    if isinstance(choices, list):
        for choice in choices:
            if not isinstance(choice, dict):
                continue
            choice_delta = choice.get("delta")
            if not isinstance(choice_delta, dict):
                continue
            content = choice_delta.get("content")
            if isinstance(content, str) and content.strip():
                return True
    return False


command = [
    "curl",
    "--silent",
    "--show-error",
    "--no-buffer",
    "--connect-timeout",
    connect_timeout,
    "--max-time",
    timeout,
    "--header",
    f"@{auth_header}",
    "--header",
    "Accept: text/event-stream",
    "--header",
    "Content-Type: application/json",
    "--request",
    "POST",
    "--data-binary",
    f"@{request_body}",
    "--write-out",
    "\n__CURL_METRICS__\t%{http_code}\t%{time_connect}\t"
    "%{time_starttransfer}\t%{time_total}\n",
    url,
]

with open(error_path, "wb") as error_file:
    started_ns = time.monotonic_ns()
    process = subprocess.Popen(
        command,
        stdout=subprocess.PIPE,
        stderr=error_file,
        bufsize=0,
    )
    for raw_line in process.stdout:
        line = raw_line.rstrip(b"\r\n")
        if line.startswith(b"__CURL_METRICS__\t"):
            parts = line.decode("ascii", "replace").split("\t")
            if len(parts) == 5:
                metrics = {
                    "http": parts[1],
                    "connect": parts[2],
                    "ttfb": parts[3],
                    "total": parts[4],
                }
            continue
        if not line.startswith(b"data:"):
            if line and len(non_sse) < 65536:
                non_sse.extend(line[: 65536 - len(non_sse)])
            continue

        payload = line[5:].strip()
        if not payload or payload == b"[DONE]":
            continue
        try:
            event = json.loads(payload)
        except (json.JSONDecodeError, UnicodeDecodeError):
            continue
        if not isinstance(event, dict):
            continue

        event_count += 1
        if first_event_ms is None:
            first_event_ms = elapsed_ms()
        if first_token_ms is None and has_text_delta(event):
            first_token_ms = elapsed_ms()
    curl_status = process.wait()

elapsed_total_ms = elapsed_ms()

error = None
if non_sse:
    try:
        payload = json.loads(non_sse)
        candidate = payload.get("error", payload.get("message"))
        if isinstance(candidate, dict):
            candidate = candidate.get("message", candidate.get("code"))
        if candidate is not None:
            error = str(candidate)[:240]
    except (json.JSONDecodeError, UnicodeDecodeError, AttributeError):
        pass

with open(state_path, "w", encoding="utf-8") as state_file:
    json.dump(
        {
            "events": event_count,
            "first_event_ms": first_event_ms,
            "first_token_ms": first_token_ms,
            "metrics": metrics,
            "error": error,
            "curl_status": curl_status,
            "elapsed_total_ms": elapsed_total_ms,
        },
        state_file,
    )
PY
)

set +e
python3 -c "$STREAM_RUNNER" \
  "$AUTH_HEADER" \
  "$REQUEST_BODY" \
  "$ROOT_URL/v1/responses" \
  "$CONNECT_TIMEOUT" \
  "$TIMEOUT_SECONDS" \
  "$STREAM_STATE" \
  "$STREAM_ERROR"
RUNNER_STATUS=$?
set -e

if [ "$RUNNER_STATUS" -ne 0 ] || [ ! -s "$STREAM_STATE" ]; then
  printf '[responses] stream parser failed (exit=%s)\n' "$RUNNER_STATUS" >&2
  exit 1
fi

CURL_STATUS=$(jq -r '.curl_status // 1' "$STREAM_STATE")
if [ "$CURL_STATUS" -ne 0 ]; then
  printf '[responses] curl_exit=%s error=%s\n' \
    "$CURL_STATUS" \
    "$(sanitize_line <"$STREAM_ERROR")" >&2
  exit 1
fi

HTTP_CODE=$(jq -r '.metrics.http // "000"' "$STREAM_STATE")
CONNECT_TIME=$(jq -r '.metrics.connect // "n/a"' "$STREAM_STATE")
TTFB=$(jq -r '.metrics.ttfb // "n/a"' "$STREAM_STATE")
TOTAL_TIME=$(jq -r '.metrics.total // "n/a"' "$STREAM_STATE")
ELAPSED_TOTAL_MS=$(jq -r '.elapsed_total_ms // "n/a"' "$STREAM_STATE")
EVENT_COUNT=$(jq -r '.events' "$STREAM_STATE")
FIRST_EVENT_MS=$(jq -r '.first_event_ms // "n/a"' "$STREAM_STATE")
FIRST_TOKEN_MS=$(jq -r '.first_token_ms // "n/a"' "$STREAM_STATE")

printf '[responses] http=%s connect=%ss ttfb=%ss first_sse=%sms ttft=%sms total=%sms curl_total=%ss events=%s\n' \
  "$HTTP_CODE" \
  "$CONNECT_TIME" \
  "$TTFB" \
  "$FIRST_EVENT_MS" \
  "$FIRST_TOKEN_MS" \
  "$ELAPSED_TOTAL_MS" \
  "$TOTAL_TIME" \
  "$EVENT_COUNT"

case "$HTTP_CODE" in
  2??) ;;
  *)
    printf '[responses] error=response_body_redacted\n' >&2
    exit 1
    ;;
esac

if [ "$FIRST_EVENT_MS" = n/a ]; then
  printf '[responses] error=no valid SSE data event received\n' >&2
  exit 1
fi
if [ "$FIRST_TOKEN_MS" = n/a ]; then
  printf '[responses] error=no text delta received; TTFT is unavailable\n' >&2
  exit 1
fi
