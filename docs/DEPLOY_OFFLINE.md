# 离线部署指南

离线环境同样基于精简运行栈：`postgres` + `platform-api` + `platform-web`（以及可选 `emqx`、`embedding`、`reranker`、`protocol-runner`）。

## 1. 准备离线镜像
在与目标机架构相同的联网构建机运行，按需添加 `--profile emqx`、`--profile embedding` 等。Windows 使用对应的 PowerShell 脚本。已有 Docker 的目标可用 `--skip-docker-runtime` 省去 Linux 运行包。

```bash
bash scripts/package-offline.sh --output-dir offline-bundles
```

## 2. 目标机导入与启动

传输并解压生成的归档，进入包含 `compose.yaml` 的目录。私有包内含独立的 `.env.offline`，请限制访问，公开包首次启动在目标机初始化。已有部署先沿用原配置。按[部署总览](DEPLOYMENT.md)设置组件地址，确认 `COMPOSE_PROFILES` 与打包组件一致。

```bash
bash scripts/deploy-offline.sh
```

脚本检查镜像 SHA-256 后导入，启动时禁用拉取和构建。

- 若内网无法访问外部 Embedding API，可同时启用 `--profile embedding` 使用本地 CPU `bge-m3` 向量服务，并将 `IOT_EMBEDDING_URL` 指向 `http://embedding:8080/v1/embeddings`。
- 升级时保持 Compose 项目名与数据卷不变，切勿执行 `docker compose down -v`。
