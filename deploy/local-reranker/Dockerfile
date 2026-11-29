# syntax=docker/dockerfile:1.7
#
# Optional knowledge reranker model on llama.cpp server (profile "reranker"):
# bge-reranker-v2-m3 (Q8_0 GGUF), downloaded at build time and verified by SHA-256.
ARG LLAMA_CPP_IMAGE=ghcr.io/ggml-org/llama.cpp:server-b11382@sha256:559ac229adefe0f7e2d4e32f5222f26927b6bb8ba44b9db08e2544afebf41984
FROM ${LLAMA_CPP_IMAGE}

ARG HF_ENDPOINT=https://huggingface.co

LABEL org.opencontainers.image.title="TorchLink local reranker model" \
      org.opencontainers.image.description="llama.cpp b11382 with bge-reranker-v2-m3 (Q8_0)"

RUN mkdir -p /models

RUN curl -fL --retry 5 --retry-delay 5 --retry-all-errors -o /models/bge-reranker-v2-m3-Q8_0.gguf \
      "${HF_ENDPOINT%/}/gpustack/bge-reranker-v2-m3-GGUF/resolve/3093af03b1a635e67b084b1d8c03c5f5e020fd05/bge-reranker-v2-m3-Q8_0.gguf" \
    && echo 'a43c7c9b11a4c1517e5bf95151960e1621d1b72f7a493364b01e386cf1aaa1d3  /models/bge-reranker-v2-m3-Q8_0.gguf' | sha256sum -c -

ENV LLAMA_ARG_HOST=0.0.0.0 \
    LLAMA_ARG_PORT=8080 \
    LLAMA_ARG_CTX_SIZE=8192 \
    LLAMA_ARG_BATCH=8192 \
    LLAMA_ARG_UBATCH=8192
EXPOSE 8080
