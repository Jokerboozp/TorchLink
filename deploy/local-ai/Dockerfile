# syntax=docker/dockerfile:1.7
#
# Bundled knowledge embedding model on llama.cpp server, for linux/amd64 and
# linux/arm64: bge-m3 (1024 dimensions, Q4_K_M GGUF, ~418 MiB). Reranking is
# packaged separately in deploy/local-reranker (profile "reranker", optional).
#
# Models are downloaded at build time from a pinned revision and verified by
# SHA-256, so running containers and offline packages never download.
ARG LLAMA_CPP_IMAGE=ghcr.io/ggml-org/llama.cpp:server-b11382@sha256:559ac229adefe0f7e2d4e32f5222f26927b6bb8ba44b9db08e2544afebf41984
FROM ${LLAMA_CPP_IMAGE}

ARG HF_ENDPOINT=https://huggingface.co

LABEL org.opencontainers.image.title="TorchLink local embedding model" \
      org.opencontainers.image.description="llama.cpp b11382 with bge-m3 (Q4_K_M)"

RUN mkdir -p /models

RUN curl -fL --retry 5 --retry-delay 5 --retry-all-errors -o /models/bge-m3-Q4_K_M.gguf \
      "${HF_ENDPOINT%/}/gpustack/bge-m3-GGUF/resolve/2d48f1737679ad900d5c26c5aad5410e9c70fdca/bge-m3-Q4_K_M.gguf" \
    && echo '6d39681b26c61279ac1f82db35a04a05009e94c415b51c858ff571489a82fc06  /models/bge-m3-Q4_K_M.gguf' | sha256sum -c -

ENV LLAMA_ARG_HOST=0.0.0.0 \
    LLAMA_ARG_PORT=8080 \
    LLAMA_ARG_CTX_SIZE=8192 \
    LLAMA_ARG_BATCH=8192 \
    LLAMA_ARG_UBATCH=8192
EXPOSE 8080
