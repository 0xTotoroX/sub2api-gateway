# Sub2API Model Router

一个轻量 Go Gateway，把 CC Switch / Codex 的多个模型入口统一到一个本机
OpenAI-compatible 地址，并通过 Web 页面控制 Group 和具体模型的发布状态。

A small Go Gateway that exposes models from multiple Sub2API Groups through one
local OpenAI-compatible endpoint, with Web controls for publishing Groups and
individual models.

```text
CC Switch / Codex
        ↓ http://127.0.0.1:4000/v1
sub2api-model-router (Docker)
        ↓ http://sub2api:8080
Sub2API
  ├─ GPT group #12
  ├─ Claude group #13
  ├─ Grok group #14
  ├─ DeepSeek group #15
  └─ Gemini group #16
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
- 内嵌 Apple 风格 Web 控制台，支持深色模式、降低动态效果、降低透明度和增强对比度偏好：`http://127.0.0.1:4000/admin`。
  Embedded Apple-inspired Web console with dark mode, reduced-motion, reduced-transparency, and increased-contrast support: `http://127.0.0.1:4000/admin`.
- 访问 `http://127.0.0.1:4000/` 会自动进入管理页面。
  Opening `http://127.0.0.1:4000/` redirects to the Admin page.
- Docker 只绑定宿主机回环地址，并把发布状态保存在命名卷中。
  Docker binds only to loopback and stores publication state in a named volume.

## 当前部署方式 / Current deployment

是的，当前项目部署在 Docker 中。Gateway 本身是独立的 Compose 服务，不会创建、
重启或迁移 Sub2API、PostgreSQL、Redis；它只加入已有的
`sub2api_sub2api-network`，并通过 Docker DNS 访问 `http://sub2api:8080`。

Yes. The current project is deployed in Docker. The Gateway is an independent
Compose service: it does not create, restart, or migrate Sub2API, PostgreSQL, or
Redis. It joins the existing `sub2api_sub2api-network` and reaches Sub2API at
`http://sub2api:8080` through Docker DNS.

Docker naming is aligned with this repository:

```text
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
- 已准备 Gateway Token 和各 Sub2API Group key。
  Prepare the Gateway token and one Sub2API Group key per route.

### 执行 / Run

在项目根目录执行：

Run from the repository root:

```bash
./deploy/one-click.sh
```

第一次执行会创建 `deploy/.env` 并设置权限 `600`，然后提示填写密钥；填写完成后
再次执行同一条命令即可构建镜像、启动 Gateway、等待健康检查并打印管理页面地址。

On the first run, the script creates `deploy/.env` with mode `600` and asks you
to fill in the secrets. Run the same command again to build the image, start the
Gateway, wait for the health check, and print the Admin URL.

也可以手动执行：

Manual equivalent:

```bash
cp deploy/.env.example deploy/.env
chmod 600 deploy/.env
# 编辑 deploy/.env，填写 ROUTER_TOKEN 和 SUB2API_KEY_*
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

1. 打开 `http://127.0.0.1:4000/admin` 查看通路和模型状态。
   Open the Admin page to inspect Group and model availability.
2. 在 Gateway 页面打开或关闭 Group / 模型。
   Toggle Groups or individual models in the Gateway.
3. 在 CC Switch 中执行 **Fetch Models → Save**。
   In CC Switch, run **Fetch Models → Save**.
4. Codex 继续使用同一个 Provider，通过模型选择直接切换平台。
   Keep one Provider in Codex and switch platforms by selecting a model.

CC Switch 使用 Gateway 的 `ROUTER_TOKEN`，不使用任何 Sub2API Group key。
CC Switch uses the Gateway `ROUTER_TOKEN`; never put a Sub2API Group key there.

## 文档 / Documentation

- [`AGENTS.md`](AGENTS.md)：项目边界、设计 skill 调用流程和 UI 验收门槛。
  Project boundaries, design-skill workflow, and the UI acceptance gate.
- [`docs/ui-design.md`](docs/ui-design.md)：Web 控制台的长期设计契约、动效规范和调用示例。
  Durable Web-console design contract, motion rules, and skill recipes.
- [`gateway/README.md`](gateway/README.md)：API、路由和 Web 控制台说明。
  API, routing, and Web console behavior.
- [`deploy/README.md`](deploy/README.md)：Docker 运维、升级、迁移和回滚。
  Docker operations, upgrade, migration, and rollback.
