<p align="center">
  <img src="./gateway/web/icon.svg" width="104" alt="Sub2API Gateway">
</p>

<h1 align="center">Sub2API Gateway</h1>

<p align="center">
  为 CC Switch 与 Codex 提供模型目录筛选和精确路由的本地网关。
</p>

<p align="center">
  <a href="./README.md">简体中文</a> · <a href="./README_EN.md">English</a>
</p>

<p align="center">
  <img src="./assets/console-overview.png" width="960" alt="Sub2API Gateway 控制台总览">
</p>

> [!IMPORTANT]
> ## 功能冻结
>
> 自 2026-07-28 起，本项目不再新增功能，也不再进行常规维护。新建多平台聚合链路请优先使用 Sub2API 原生 [Composite 分组](https://github.com/Wei-Shaw/sub2api/blob/main/docs/COMPOSITE_GROUPS.md)。
>
> 现有 `:4000` Gateway 可以在完成迁移验证前继续运行。Composite 覆盖了本项目最初的核心用途，但两者并不完全等价。

## 它做什么

- 将多个 Sub2API Group 的模型目录汇入一个本地 OpenAI-compatible 入口。
- 在 Web 控制台按 Group 和模型控制下游可见目录。
- 按精确模型映射回对应的源 Group，不猜测名称前缀，也不跨 Group 自动降级。
- 透明转发 `/v1/responses` 与 `/v1/chat/completions`，记录目录状态、请求结果、TTFB、可见文本 TTFT 和总耗时。

## 迁移到 Composite 分组

新部署建议直接使用 Sub2API 的 [Composite 分组操作说明](https://github.com/Wei-Shaw/sub2api/blob/main/docs/COMPOSITE_GROUPS.md) 和 [实现 PR #3581](https://github.com/Wei-Shaw/sub2api/pull/3581)。迁移时请：

1. 创建 Composite API Key，并通过 `:8080/v1` 发起真实流式请求。
2. 确认所需模型都已发布，再在 CC Switch 中执行 **Fetch Models -> Save**。
3. 保留原有 Gateway，直到模型目录和协议路径都已验证。
4. 验证完成后，再停用 `:4000` 服务。

Gateway 仍保留按精确 Group ID 路由、独立发布开关与请求观测能力；Composite 则按目标平台及其绑定账号池调度。请按实际需求判断迁移时机。

### Codex / CC Switch 当前限制

> [!WARNING]
> 截至 2026-07-28，CC Switch 为部分第三方 `Responses` Provider 生成的 Codex 模型目录，可能只声明 `none` 与 `high` 两档推理强度。因此 Codex 菜单不会提供 `low`、`medium`、`xhigh`、`max` 或 `ultra`，即使 Sub2API 的上游模型本身可能支持这些值。
>
> 这是 CC Switch 的模型能力目录兼容性限制，不代表 Sub2API Composite 不能路由该模型。迁移前请实际验证 Codex 菜单、工具调用和流式请求；如果工作流依赖完整的模型级能力声明，请保留可工作的 `:4000` Gateway，直到 CC Switch 的对应修复进入正式版本。
>
> 相关进展：[Issue #5266](https://github.com/farion1231/cc-switch/issues/5266)、[Issue #5234](https://github.com/farion1231/cc-switch/issues/5234)、[PR #5265](https://github.com/farion1231/cc-switch/pull/5265)。

## 使用现有 Gateway

```bash
./deploy/one-click.sh
```

首次启动后，打开 `http://127.0.0.1:4000/admin#settings`，填写 Gateway 容器可访问的 Sub2API Base URL 和需要启用的 Group Key。随后在控制台发布模型，并在 CC Switch 中刷新目录。

## 运行时兼容

仓库已改名为 `sub2api-gateway`，但 Compose 项目、镜像、容器和状态卷继续保留历史 `sub2api-model-router` 前缀，避免已有 `:4000` 服务和持久化状态被重建。不要因仓库改名而修改这些运行时标识。

## 文档

- [`assets/`](./assets/)：README 使用的项目头像引用与实机控制台展示图。
- [Gateway 技术说明](./gateway/README.md)
- [Docker 部署、升级与回滚](./deploy/README.md)
- [Web 控制台设计契约](./docs/ui-design.md)
- [项目边界与贡献约束](./AGENTS.md)
