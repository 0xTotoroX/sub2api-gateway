<p align="center">
  <img src="./gateway/web/icon.svg" width="104" alt="Sub2API Gateway">
</p>

<h1 align="center">Sub2API Gateway</h1>

<p align="center">
  A local model gateway for catalog curation and exact routing to CC Switch and Codex.
</p>

<p align="center">
  <a href="./README.md">简体中文</a> · <a href="./README_EN.md">English</a>
</p>

<p align="center">
  <img src="./assets/console-overview.png" width="960" alt="Sub2API Gateway console overview">
</p>

> [!IMPORTANT]
> ## Feature Frozen
>
> From 2026-07-28, this project no longer receives new features or routine maintenance. For new multi-provider aggregation deployments, use Sub2API [Composite Groups](https://github.com/Wei-Shaw/sub2api/blob/main/docs/COMPOSITE_GROUPS.md).
>
> An existing Gateway on `:4000` can continue to run until migration validation is complete. Composite Groups cover this project's original core use case, but the two systems are not behaviorally identical.

## What It Does

- Aggregates model catalogs from multiple Sub2API Groups behind one local OpenAI-compatible endpoint.
- Curates the downstream catalog by Group and model from a Web console.
- Routes each request to its exact source Group without prefix guessing or cross-Group fallback.
- Transparently forwards `/v1/responses` and `/v1/chat/completions`, with catalog state, request outcome, TTFB, visible-text TTFT, and total duration telemetry.

## Migrate To Composite Groups

For new deployments, follow the [Composite Groups operator guide](https://github.com/Wei-Shaw/sub2api/blob/main/docs/COMPOSITE_GROUPS.md) and [implementation PR #3581](https://github.com/Wei-Shaw/sub2api/pull/3581):

1. Create a Composite API key and make a real streaming request through `:8080/v1`.
2. Confirm that the required models are published, then use **Fetch Models -> Save** in CC Switch.
3. Keep the existing Gateway in place until the model catalog and protocol paths are validated.
4. Retire the `:4000` service only after that validation succeeds.

The Gateway retains exact Group-ID routing, independent publication switches, and request observability. Composite Groups schedule by target platform and its bound account pool. Choose the migration point based on the behavior you need.

## Use An Existing Gateway

```bash
./deploy/one-click.sh
```

After the first start, open `http://127.0.0.1:4000/admin#settings`, enter the Sub2API Base URL reachable from the Gateway container and the Group keys to enable, publish the intended models, then refresh the catalog in CC Switch.

## Runtime Compatibility

The repository is now named `sub2api-gateway`. The Compose project, image, container, and state volume deliberately keep the legacy `sub2api-model-router` prefix so an existing `:4000` service and its persistent state are not recreated. Do not rename these runtime identifiers as part of the repository rename.

## Documentation

- [`assets/`](./assets/): README presentation assets, including the live console screenshot.
- [Gateway technical reference](./gateway/README.md)
- [Docker deployment, upgrade, and rollback](./deploy/README.md)
- [Web console design contract](./docs/ui-design.md)
- [Project boundaries and contribution constraints](./AGENTS.md)
