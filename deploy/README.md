# Docker Deployment / Docker 部署

This Compose project builds only the `sub2api-model-router` Gateway. It joins
the existing `sub2api_sub2api-network` and reaches Sub2API at
`http://sub2api:8080`; it does not create, restart, or migrate Sub2API,
PostgreSQL, or Redis.

本 Compose 项目只构建 `sub2api-model-router` Gateway。它加入已有的
`sub2api_sub2api-network`，通过 `http://sub2api:8080` 访问 Sub2API；不会创建、
重启或迁移 Sub2API、PostgreSQL、Redis。

```text
Compose project: sub2api-model-router
Service:         gateway
Image:           sub2api-model-router:0.4.0
Container:       sub2api-model-router-gateway-1
State volume:    sub2api-model-router_router-state
Host endpoint:   127.0.0.1:4000
```

## One-click deployment / 一键部署

From the repository root / 在项目根目录执行：

```bash
./deploy/one-click.sh
```

The script will / 脚本会：

1. Create `deploy/.env` from `.env.example` on the first run and set mode `600`.
   首次运行时从模板创建 `deploy/.env` 并设置权限 `600`。
2. Stop with a clear message while `REPLACE_*` placeholders remain.
   如果仍有 `REPLACE_*` 占位符，提示填写密钥后退出。
3. Verify `sub2api_sub2api-network` exists.
   检查外部 Docker 网络是否存在。
4. Create or reuse the external state volume `sub2api-model-router_router-state`.
   创建或复用外部状态卷 `sub2api-model-router_router-state`。
5. Validate Compose, build the Gateway image, and start the `gateway` service.
   校验 Compose、构建镜像并启动 `gateway` 服务。
6. Wait for `/health` to report `ready=true`.
   等待 `/health` 返回 `ready=true`。

Fill these values in `deploy/.env` / 在 `deploy/.env` 填写：

```dotenv
GATEWAY_IMAGE=sub2api-model-router:0.4.0
ROUTER_TOKEN=REPLACE_WITH_RANDOM_ROUTER_TOKEN
SUB2API_KEY_GPT=REPLACE_WITH_SUB2API_GROUP_12_KEY
SUB2API_KEY_CLAUDE=REPLACE_WITH_SUB2API_GROUP_13_KEY
SUB2API_KEY_GROK=REPLACE_WITH_SUB2API_GROUP_14_KEY
SUB2API_KEY_DEEPSEEK=REPLACE_WITH_SUB2API_GROUP_15_KEY
SUB2API_KEY_GEMINI=REPLACE_WITH_SUB2API_GROUP_16_KEY
```

The `ROUTER_TOKEN` is the key entered in CC Switch. Sub2API Group keys stay
inside the Gateway container and must never be entered in CC Switch.

`ROUTER_TOKEN` 是 CC Switch 中填写的 key。Sub2API Group key 只放在 Gateway 容器
内部，不能填写到 CC Switch。

## Manual deployment / 手动部署

```bash
cd deploy
cp .env.example .env
chmod 600 .env
# Edit .env and replace every REPLACE_* value.

docker network inspect sub2api_sub2api-network >/dev/null
docker volume create sub2api-model-router_router-state
docker compose --env-file .env -f docker-compose.yml config --quiet
docker compose --env-file .env -f docker-compose.yml up -d --build
docker compose --env-file .env -f docker-compose.yml ps
```

Check readiness / 检查健康状态：

```bash
curl --fail --silent --show-error http://127.0.0.1:4000/health |
  jq -e '.ready == true'
```

Open the Web console / 打开 Web 控制台：

```text
http://127.0.0.1:4000/admin
```

The root URL `http://127.0.0.1:4000/` redirects to the same console. The
container entrypoint repairs the named-volume directory ownership on every start,
then runs the Gateway as the unprivileged `gateway` user.

根地址 `http://127.0.0.1:4000/` 会跳转到同一控制台。容器每次启动时会先修复
named volume 目录权限，再以非特权 `gateway` 用户运行 Gateway。

## Publication controls / 发布开关

The Web console can publish or hide an entire Group and can independently switch
models in that Group. Hidden routes remain visible in Admin but disappear from
`/v1/models`. After changing switches, run **Fetch Models → Save** in CC Switch.

Web 控制台支持关闭整个 Group，也支持只发布 Group 中的指定模型。隐藏路由仍在
Admin 中显示，但不会出现在 `/v1/models`。修改开关后，在 CC Switch 执行
**Fetch Models → Save**。

Group IDs and exact model whitelists remain in `../gateway/router.json`. A
refresh updates only those configured Groups; it does not discover new Sub2API
Groups. The current service uses one shared Sub2API upstream and does not yet
attach independent CPA/CLIProxyAPI-style upstreams per Group.

Group ID 和精确模型白名单仍由 `../gateway/router.json` 定义。刷新只更新已有配置的
Group，不会自动发现新的 Sub2API Group。当前服务共用一个 Sub2API 上游，尚未为
CPA/CLIProxyAPI 等项目提供独立的 `upstream_url + adapter + group_header`。

## State persistence / 状态持久化

Publication state is stored at
`/var/lib/sub2api-router/group-state.json` in the named volume
`sub2api-model-router_router-state`. The file is atomically written with mode
`0600`; `restart` and `--force-recreate` preserve the selected Group/model
switches.

发布状态保存在命名卷 `sub2api-model-router_router-state` 中的
`/var/lib/sub2api-router/group-state.json`。文件以原子方式写入，权限为 `0600`；
执行 `restart` 或 `--force-recreate` 不会丢失 Group / 模型开关。

## Operate / 运维

```bash
docker compose --env-file deploy/.env \
  -f deploy/docker-compose.yml logs --tail=100 gateway

docker compose --env-file deploy/.env \
  -f deploy/docker-compose.yml restart gateway
docker compose --env-file deploy/.env \
  -f deploy/docker-compose.yml up -d --force-recreate gateway
docker compose --env-file deploy/.env \
  -f deploy/docker-compose.yml down
```

`down` only removes this Gateway project. It leaves the external Sub2API network,
Sub2API services, and the external state volume intact. To intentionally reset all
publication switches, stop the Gateway and remove
`sub2api-model-router_router-state` explicitly.

`down` 只移除当前 Gateway 项目，不会删除外部 Sub2API 网络、Sub2API 服务或外部状态卷。
如果明确要重置所有发布开关，先停止 Gateway，再显式删除
`sub2api-model-router_router-state`。

## Migration from the old Docker name / 旧 Docker 名称迁移

The old deployment used `cc-stitch-router` and the volume
`cc-stitch-router_router-state`. Before switching to the aligned names, copy the
state file once so the current switches are preserved:

旧部署使用 `cc-stitch-router` 和 `cc-stitch-router_router-state`。切换到新名称前，
先复制一次状态文件，确保现有开关保持不变：

```bash
docker volume create sub2api-model-router_router-state
docker run --rm \
  -v cc-stitch-router_router-state:/from:ro \
  -v sub2api-model-router_router-state:/to \
  alpine:3.21 sh -c \
  'test ! -e /from/group-state.json || cp -p /from/group-state.json /to/group-state.json'
docker stop cc-stitch-router-router-1 2>/dev/null || true
./deploy/one-click.sh
```

The old container and volume can remain as rollback copies. Do not remove the old
volume until the new deployment has been verified.

旧容器和旧卷可以保留作为回滚副本。确认新部署正常前，不要删除旧卷。
