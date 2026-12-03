-include .env
export

SHELL := /bin/sh
COMPOSE := docker compose

.PHONY: help up down restart logs ps reset config migrate proto build vet test check-db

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

logs: ## показать логи всех контейнеров
	$(COMPOSE) logs -f --tail=100

reset: ## остановить контейнеры и удалить все volume (полный сброс бд/kafka/minio)
	$(COMPOSE) down -v

check-db: ## проверить создание 5 бд и изоляцию пользователей postgres
	@docker exec notely-postgres psql -U "$${POSTGRES_USER:-postgres}" -d "$${POSTGRES_DB:-postgres}" -c "\l"

proto: ## сгенерировать go-код из proto/ через docker buf
	docker run --rm -v "$(CURDIR)/proto:/workspace" -w /workspace bufbuild/buf:1.50.0 generate

vet: ## запустить go vet по всем модулям go.work
	go list -f '{{.Dir}}' -m | xargs -I{} sh -c 'cd "{}" && go vet ./...'

build: ## собрать все go-модули из go.work
	go list -f '{{.Dir}}' -m | xargs -I{} sh -c 'cd "{}" && go build ./...' 2>&1 && echo "✅ Build successful"

test: ## запустить unit-тесты go с -race по всем модулям go.work
	go list -f '{{.Dir}}' -m | xargs -I{} sh -c 'cd "{}" && go test -race ./...'
