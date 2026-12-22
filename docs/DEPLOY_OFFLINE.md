# 离线部署指南

离线环境同样基于精简运行栈：`postgres` + `platform-api` + `platform-web`（以及可选 `emqx`、`embedding`、`reranker`、`protocol-runner`）。

## 1. 准备离线镜像
在联网构建机提前构建并导出镜像：

```bash
docker compose build
docker save \
  iot-platform-postgres:17-pgvector-0.8.1 \
  iot-platform-api:latest \
  iot-platform-web:latest \
  -o torchlink-images.tar
```

如需 MQTT、本地向量检索或协议包强隔离，可将对应 profile 镜像一并导出（`emqx/emqx:5.8.6`、`iot-local-ai:local`、`iot-local-reranker:local`）。

## 2. 目标机导入与启动

```bash
# 1. 导入镜像
docker load -i torchlink-images.tar

# 2. 准备离线环境变量文件（设置强口令与 32 位以上 IOT_JWT_SECRET）
cp .env.example .env.offline

# 3. 使用 compose.yaml + compose.offline.yaml（禁止在线拉取）启动
docker compose --env-file .env.offline -f compose.yaml -f compose.offline.yaml up -d
```

- 若内网无法访问外部 Embedding API，可同时启用 `--profile embedding` 使用本地 CPU `bge-m3` 向量服务，并将 `IOT_EMBEDDING_URL` 指向 `http://embedding:8080/v1/embeddings`。
- 升级时保持 Compose 项目名与数据卷不变，切勿执行 `docker compose down -v`。
