-include .env
export

SHELL := /bin/sh
COMPOSE := docker compose
PROTO_BIN := $(CURDIR)/proto/bin

.PHONY: help up down restart frontend logs ps reset config migrate proto-tools proto build vet test check-db

help: ## показать список доступных команд
	@awk 'BEGIN {FS = ":.*##"} /^[a-zA-Z0-9_-]+:.*##/ {printf "  \033[36m%-14s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

config: ## проверить синтаксис compose.yaml
	$(COMPOSE) config --quiet && echo "compose.yaml is valid"

migrate: ## применить sql-миграции для всех 5 бд
	$(COMPOSE) run --rm migrate

up: ## поднять инфраструктуру и сервисы в фоне
	$(COMPOSE) up -d --build

down: ## остановить и удалить контейнеры (данные в volume сохраняются)
	$(COMPOSE) down

restart: ## перезапустить контейнеры
	$(COMPOSE) down && $(COMPOSE) up -d

frontend: ## запустить фронтенд в режиме разработки (npm run dev)
	@cd services/frontend && npm run dev

logs: ## показать логи всех контейнеров
	$(COMPOSE) logs -f --tail=100

reset: ## остановить контейнеры и удалить все volume (полный сброс бд/kafka/minio)
	$(COMPOSE) down -v

check-db: ## проверить создание 5 бд и изоляцию пользователей postgres
	@docker exec notely-postgres psql -U "$${POSTGRES_USER:-postgres}" -d "$${POSTGRES_DB:-postgres}" -c "\l"

proto-tools: ## установить buf и плагины генерации go-кода в proto/bin
	@cd proto && GOTOOLCHAIN=local GOBIN=$(PROTO_BIN) go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.11
	@cd proto && GOTOOLCHAIN=local GOBIN=$(PROTO_BIN) go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.5.1
	@cd proto && GOTOOLCHAIN=local GOBIN=$(PROTO_BIN) go install github.com/bufbuild/buf/cmd/buf@v1.50.0

proto: proto-tools ## провалидировать и сгенерировать go-код из proto/
	@cd proto && ./bin/buf lint && ./bin/buf generate
	@echo "proto code generated in proto/gen/go"

vet: ## запустить go vet по всем модулям go.work
	@set -e; \
	dirs=$$(go list -f '{{.Dir}}' -m); \
	for d in $$dirs; do \
		echo "== vet $$d"; \
		(cd "$$d" && go vet ./...) || exit 1; \
	done

build: ## собрать все go-модули из go.work
	@set -e; \
	dirs=$$(go list -f '{{.Dir}}' -m); \
	for d in $$dirs; do \
		echo "== build $$d"; \
		(cd "$$d" && go build ./...) || exit 1; \
	done; \
	echo "✅ Build successful"

test: ## запустить unit-тесты go с -race по всем модулям go.work
	@set -e; \
	dirs=$$(go list -f '{{.Dir}}' -m); \
	for d in $$dirs; do \
		echo "== test $$d"; \
		(cd "$$d" && go test -race -count=1 ./...) || exit 1; \
	done
