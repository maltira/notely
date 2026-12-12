# Notely

Веб-платформа для создания красиво оформленных публикаций с rich-text редактором, кастомными цветовыми схемами, подписками и real-time уведомлениями.

## Архитектура

- `services/api-gateway` — Go BFF (REST `/api/v1/*`, WebSocket proxy `/ws`, валидация JWT, бизнес rate limiting, агрегация ответов, Swagger).
- `services/identity-service` — аутентификация (access + refresh), активные сессии (IP и устройство), профили, группы/роли, настройки интерфейса.
- `services/publication-service` — публикации (TipTap `JSONB` + `plain_text`), черновики, категории, избранное, туториалы, полнотекстовый поиск.
- `services/subscription-service` — подписки, подписчики и счётчики.
- `services/notification-service` — история и настройки уведомлений, Kafka consumers, WebSocket Hub.
- `services/media-service` — загрузка, валидация, ресайз и WebP-конвертация аватаров и картинок постов в MinIO.
- `services/frontend` — SPA-клиент на React (FSD).

## Структура репозитория

```text
notely/
├── services/       # Микросервисы (Go) и фронтенд (React)
├── proto/          # Protobuf-контракты и сгенерированный Go-код
├── pkg/            # Общие Go-пакеты (config, logger, jwt, grpcutil, kafka, health)
├── nginx/          # Конфигурация Nginx (reverse proxy, IP rate limiting, /media/)
├── scripts/        # Скрипты инициализации PostgreSQL (5 БД) и MinIO
├── compose.yaml    # Локальный запуск инфраструктуры и сервисов
├── go.work         # Go Workspace
└── Makefile        # Основные команды разработки
```

## Быстрый старт

> Проект находится в активной разработке. Инструкции по запуску будут дополнены по мере реализации этапов.

```bash
cp .env.example .env
docker compose up -d --build
```

Готовый интерфейс и API доступны на `http://localhost:8080`.

Для разработки React-фронтенда запустите Vite после старта бэкенда.

```bash
cd services/frontend
npm ci
npm run dev
```

Откройте `http://localhost:3000`. Vite проксирует `/api`, `/media` и `/ws` на Nginx (`http://localhost:8080` по умолчанию). Для другого адреса Nginx задайте `VITE_PROXY_TARGET`.
