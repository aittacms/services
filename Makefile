.DEFAULT_GOAL := help
SHELL := /bin/bash

.PHONY: help build vet test openapi-check check compose-config

help: ## 显示可用命令
	@grep -E '^[a-zA-Z0-9_-]+:.*?## ' $(MAKEFILE_LIST) | sed 's/:.*##/:/' | awk -F: '{gsub(/^ /, "", $$2); printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2}'

build: ## 构建所有后端服务与公共包
	go build ./...

vet: ## 运行 go vet 静态检查
	go vet ./...

test: ## 运行全仓单元测试（含竞态检测）
	go test -race ./...

openapi-check: ## 校验各服务 OpenAPI 产物无漂移
	$(MAKE) -C services/media-api openapi-check

check: vet test openapi-check ## 运行完整本地校验（vet + test + openapi-check）

compose-config: ## 校验多服务与单服务 Docker Compose 配置
	docker compose -f deploy/compose.yml config --quiet
	docker compose -f services/media-api/docker-compose.yml config --quiet
