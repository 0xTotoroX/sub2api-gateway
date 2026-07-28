# Sub2API Gateway

一个轻量 Go Gateway：把多个 Sub2API Group 的模型目录汇入同一个守门层，
筛选后发布给 CC Switch / Codex；推理请求再按精确模型映射返回对应 Group。

A focused local Go Gateway that aggregates catalogs from multiple Sub2API Groups,
gates what CC Switch / Codex can see, and maps inference requests back to the
exact source Group.

> [!IMPORTANT]
> ## Maintenance status / 维护状态：功能冻结
>
> From 2026-07-28, this project is feature-frozen: no new features or routine
> maintenance are planned. For new multi-provider aggregation deployments, use
> Sub2API's native **Composite Groups** instead:
> [operator guide](https://github.com/Wei-Shaw/sub2api/blob/main/docs/COMPOSITE_GROUPS.md)
> and [implementation PR #3581](https://github.com/Wei-Shaw/sub2api/pull/3581).
>
> Composite Groups bind provider accounts into one Sub2API group, resolve a
> requested model to a concrete provider, and can publish a curated
> `/v1/models` list to downstream clients. This covers the primary reason this
> the Gateway was created: one downstream provider with a manageable multi-model
> catalog.
>
> This is not a claim of complete behavioral equivalence. The Gateway still
> routes to exact source Group IDs and has its own publication/observability
> controls, while Composite routes select a concrete platform and its bound
> account pool. Keep an existing `:4000` deployment running during migration;
> create a Composite API key, test real streaming requests through `:8080/v1`,
> refresh the CC Switch catalog, then retire the Gateway only after the required
> models and protocol paths pass.
>
> 自 2026-07-28 起，本项目进入功能冻结：不再新增功能，也不再进行常规维护。
> 新建多平台聚合链路请优先使用 Sub2API 原生 **Composite 分组**。它能把多个平台
> 账号绑定到一个分组，按请求模型选择实际平台，并向下游发布精简后的 `/v1/models`
> 目录，覆盖本项目最初的核心用途。
>
> 这不表示两者已经完全等价：Gateway 仍按精确 Group ID 路由，并保留独立的
> 发布与观测能力；Composite 按目标平台及其绑定账号池调度。迁移期间请保留现有
> `:4000` 服务，先使用 Composite Key 经 `:8080/v1` 完成真实流式请求和 CC Switch
> 目录验证，再决定是否停用本项目。

```text
目录流：Sub2API Groups → Sub2API Gateway :4000 → CC Switch / Codex
请求流：CC Switch / Codex → Sub2API Gateway :4000 → 精确 Sub2API Group
```

## 功能 / Features

- 精确的 model-to-group 路由，不猜前缀、不跨 Group 自动降级。
  Exact model-to-group routing; no prefix guessing or cross-Group fallback.
- Web 页面支持 Group 级和模型级发布开关。
  Web controls for Group-level and per-model publishing switches.
- OpenAI-compatible `/v1/models`、`/v1/responses` 和
  `/v1/chat/completions`。
  OpenAI-compatible `/v1/models`, `/v1/responses`, and
  `/v1/chat/completions` endpoints.
- 透明转发 HTTP/SSE，并记录 TTFB、可见文本 TTFT 和总耗时。
  Transparent HTTP/SSE forwarding with TTFB, visible-text TTFT, and total-time
  measurements.
- 内嵌 Grok/X 式黑白 Web 控制台，可配置 Sub2API 地址和各 Group key，并支持深色模式、降低动态效果、降低透明度和增强对比度偏好：`http://127.0.0.1:4000/admin`。
  Embedded monochrome Web console inspired by Grok/X, with Sub2API URL and Group-key settings plus dark mode, reduced-motion, reduced-transparency, and increased-contrast support: `http://127.0.0.1:4000/admin`.
- 访问 `http://127.0.0.1:4000/` 会自动进入管理页面。
  Opening `http://127.0.0.1:4000/` redirects to the Admin page.
- Docker 只绑定宿主机回环地址，并把发布状态保存在命名卷中。
  Docker binds only to loopback and stores publication state in a named volume.

## 当前部署方式 / Current deployment

是的，当前项目部署在 Docker 中。Gateway 是独立的 Compose 服务，不会创建、
重启或迁移 Sub2API、PostgreSQL、Redis；它只加入已有的
`sub2api_sub2api-network`，并通过 Docker DNS 访问 `http://sub2api:8080`。

Yes. The current project is deployed in Docker. The Gateway is an independent
Compose service: it does not create, restart, or migrate Sub2API, PostgreSQL, or
Redis. It joins the existing `sub2api_sub2api-network` and reaches Sub2API at
`http://sub2api:8080` through Docker DNS.

The repository is named `sub2api-gateway`, but these runtime identifiers intentionally
retain the legacy `sub2api-model-router` prefix so existing containers and persistent
state remain untouched. Do not rename them as part of the repository rename.

仓库名为 `sub2api-gateway`，但以下运行时标识特意保留历史
`sub2api-model-router` 前缀，以确保已有容器和持久化状态不受影响；不要因仓库改名
而修改它们。

```text
Repository:      sub2api-gateway
Compose project: sub2api-model-router
Service:         gateway
Image:           sub2api-model-router:0.4.0
Container:       sub2api-model-router-gateway-1
State volume:    sub2api-model-router_router-state
```

## 一键部署 / One-click deployment

### 前置条件 / Prerequisites

- Docker Desktop 或 Docker Engine + Compose v2。
  Docker Desktop or Docker Engine with Compose v2.
- Sub2API 已运行，并且外部网络存在：`sub2api_sub2api-network`。
  Sub2API must be running and the external network
  `sub2api_sub2api-network` must exist.
- 知道 Sub2API 在 Gateway 容器中可访问的地址；同一 Docker 网络通常是 `http://sub2api:8080`。
  Know the Sub2API URL reachable from the Gateway container; on the shared Docker network this is usually `http://sub2api:8080`.

### 执行 / Run

在项目根目录执行：

Run from the repository root:

```bash
./deploy/one-click.sh
```

第一次执行会创建 `deploy/.env`、设置权限 `600`、自动生成 Gateway Token（环境变量仍为
`ROUTER_TOKEN`），然后构建并启动 Gateway。即使 Group key 尚未填写，管理页面也会先启动；随后打开“上游设置”填写
Sub2API Base URL 和需要启用的 Group key。

On the first run, the script creates `deploy/.env` with mode `600`, generates a
Gateway Token (`ROUTER_TOKEN`), then builds and starts the Gateway. The Admin page starts even when
Group keys are still empty; use **Upstream Settings** to enter the Sub2API Base
URL and the keys for routes you intend to enable.

也可以手动执行：

Manual equivalent:

```bash
cp deploy/.env.example deploy/.env
chmod 600 deploy/.env
# ROUTER_TOKEN 必填；SUB2API_URL 和 SUB2API_KEY_* 也可稍后在 Web 中配置
docker volume create sub2api-model-router_router-state
docker compose --env-file deploy/.env \
  -f deploy/docker-compose.yml up -d --build
curl --noproxy '*' http://127.0.0.1:4000/health
```

## 目录结构 / Repository layout

```text
gateway/          Go service, embedded Web console, configuration, and tests
deploy/           Docker Compose file, env template, and one-click installer
scripts/          Operational measurement helpers
```

本地密钥、备份、数据库 dump 和上游源码不提交到 Git。
Local secrets, backups, database dumps, and upstream source checkouts are not
committed to Git.

## 使用流程 / Daily workflow

1. 首次打开 `http://127.0.0.1:4000/admin#settings`，填写 Sub2API Base URL 和各 Group key。
   On first use, open the Settings section and enter the Sub2API Base URL and Group keys.
2. 在 Gateway 页面查看状态，并打开或关闭 Group / 模型。
   Toggle Groups or individual models in the Gateway.
3. 在 CC Switch 中执行 **Fetch Models → Save**。
   In CC Switch, run **Fetch Models → Save**.
4. Codex 继续使用同一个 Provider，通过模型选择直接切换平台。
   Keep one Provider in Codex and switch platforms by selecting a model.

CC Switch 使用 Gateway Token（配置名为 `ROUTER_TOKEN`），不使用任何 Sub2API Group key。
CC Switch uses the Gateway Token (`ROUTER_TOKEN`); never put a Sub2API Group key there.

Gateway 不扫描本机端口，也不从 Sub2API 自动创建 Group。`router.json` 定义 Group ID、
平台、key 环境变量和可选模型 seed；推理入口会接纳启用 Group 上游 `/v1/models` 里的全部模型。
公共目录仍由 Admin 发布开关控制。新增 Group 需要改 `router.json` 并 rebuild；新增上游模型通常不用改 seed。

The Gateway does not scan host ports or create Groups from Sub2API. `router.json`
defines Group IDs, platforms, key env vars, and optional model seeds. Inference accepts
all models from an enabled group's upstream `/v1/models` cache; the public catalog is still
filtered by Admin publish switches. Add Groups by editing `router.json` and rebuilding.
New upstream models usually do not need a seed edit.

## 文档 / Documentation

- [`AGENTS.md`](AGENTS.md)：项目边界、设计 skill 调用流程和 UI 验收门槛。
  Project boundaries, design-skill workflow, and the UI acceptance gate.
- [`docs/ui-design.md`](docs/ui-design.md)：Web 控制台的长期设计契约、动效规范和调用示例。
  Durable Web-console design contract, motion rules, and skill recipes.
- [`gateway/README.md`](gateway/README.md)：API、精确映射和 Web 控制台说明。
  API, exact mapping, and Web console behavior.
- [`deploy/README.md`](deploy/README.md)：Docker 运维、升级、迁移和回滚。
  Docker operations, upgrade, migration, and rollback.
