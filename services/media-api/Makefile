.DEFAULT_GOAL := help
SHELL := /bin/bash
COMPOSE := docker compose
COMPOSE_FILE := docker-compose.yml

.PHONY: help openapi openapi-check compose-config build migrate up down ps logs e2e

help: ## 显示可用命令
	@grep -E '^[a-zA-Z0-9_-]+:.*?## ' $(MAKEFILE_LIST) | sed 's/:.*##/:/' | awk -F: '{gsub(/^ /, "", $$2); printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2}'

GOCTL_VERSION := 1.10.1
OPENAPI_PLUGIN := $(CURDIR)/scripts/goctl-openapi.sh
OPENAPI_RAW_DIR := $(CURDIR)/openapi/raw

openapi: ## 从 media.api 生成 raw OpenAPI 3.1，再生成发布版与运行时文档
	@test "$$(goctl --version | awk '{print $$3}')" = "$(GOCTL_VERSION)" || { echo "goctl $(GOCTL_VERSION) required" >&2; exit 1; }
	goctl api validate --api media.api
	@mkdir -p "$(OPENAPI_RAW_DIR)"
	goctl api plugin -plugin $(OPENAPI_PLUGIN)="openapi -filename media-api.openapi.yaml" -api media.api -dir "$(OPENAPI_RAW_DIR)"
	go run ./cmd/openapi-projector -root "$(CURDIR)"

openapi-check: ## 从空临时目录重生成并校验已提交 OpenAPI 无漂移
	@tmp="$$(mktemp -d)"; trap 'rm -rf "$$tmp"' EXIT; \
	test "$$(goctl --version | awk '{print $$3}')" = "$(GOCTL_VERSION)" || { echo "goctl $(GOCTL_VERSION) required" >&2; exit 1; }; \
	goctl api validate --api media.api; \
	goctl api plugin -plugin $(OPENAPI_PLUGIN)="openapi -filename media-api.openapi.yaml" -api media.api -dir "$$tmp"; \
	cmp -s "$$tmp/media-api.openapi.yaml" "$(OPENAPI_RAW_DIR)/media-api.openapi.yaml" || { echo "generated file is stale: openapi/raw/media-api.openapi.yaml" >&2; exit 1; }; \
	go run ./cmd/openapi-projector -root "$(CURDIR)" --check

compose-config: ## 校验 Compose 配置和必需环境变量
	$(COMPOSE) -f $(COMPOSE_FILE) config --quiet

build: openapi compose-config ## 先生成 OpenAPI，再构建 media-api 镜像
	$(COMPOSE) -f $(COMPOSE_FILE) build media-api

migrate: compose-config ## 对配置的 PostgreSQL 执行未应用迁移
	$(COMPOSE) -f $(COMPOSE_FILE) run --rm migrate

up: openapi compose-config ## 先生成 OpenAPI，再构建、迁移并启动 media-api
	$(COMPOSE) -f $(COMPOSE_FILE) up --build --detach --wait

down: ## 停止服务并保留 Local Storage volume
	$(COMPOSE) -f $(COMPOSE_FILE) down

ps: ## 查看 Compose 服务状态
	$(COMPOSE) -f $(COMPOSE_FILE) ps

logs: ## 持续查看 media-api 日志
	$(COMPOSE) -f $(COMPOSE_FILE) logs --follow media-api

e2e: ## 使用 curl + jq 验证已启动的本地 media-api CMS 业务流程
	@./e2e/cms-media-library.sh
