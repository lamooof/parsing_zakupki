# Тендерный радар

Go-приложение для поиска закупок на zakupki.gov.ru. В комплекте — адаптивный веб-интерфейс, фоновый Chrome-парсер, HTTP API, PostgreSQL 18 и подключение к внешнему S3-хранилищу.

## Запуск в Docker

```bash
docker compose up --build -d
```

Откройте <http://localhost:8080>. База и скачанные документы хранятся в Docker volumes и сохраняются после перезапуска.

При первом запуске приложение создаёт администратора из `AUTH_EMAIL` и `AUTH_PASSWORD` в `.env`. Пароль сохраняется в PostgreSQL только как хеш. Файл `.env` исключён из Git.

Остановка:

```bash
docker compose down
```

Удаление контейнеров вместе со всеми данными:

```bash
docker compose down -v
```

## Возможности интерфейса

- запуск отдельных поисков по любому количеству фраз (одна фраза на строку);
- произвольная глубина поиска с автоматической остановкой на пустой странице;
- фильтр по этапам закупки и диапазону дат размещения;
- опциональный разбор полных карточек и скачивание документов;
- сохраняемые мониторинги с интервалом 1, 6, 12 или 24 часа;
- пауза, возобновление и ручной запуск мониторинга;
- уведомления в интерфейсе, через webhook и Telegram — дайджестом или по одной закупке;
- очередь и история фоновых заданий без блокировки страницы;
- сводка по количеству и объёму закупок;
- фильтр по названию и номеру;
- прямые ссылки на карточки ЕИС.

## Конфигурация

Основные переменные окружения задаются в `compose.yaml`:

- `DATABASE_URL` — строка подключения PostgreSQL;
- `HTTP_ADDR` — адрес веб-сервера;
- `ZAKUPKI_BROWSER_PATH` — Chromium внутри контейнера;
- `ZAKUPKI_IGNORE_CERT_ERRORS` — поддержка сред с TLS-прокси;
- `ZAKUPKI_DOCUMENTS_DIR` — каталог документов.
- `MONITOR_SECRET_KEY` — base64-строка из 32 случайных байт для шифрования Telegram bot token в PostgreSQL.
- `AUTH_ENABLED` — включает форму входа и защиту интерфейса/API;
- `AUTH_EMAIL`, `AUTH_PASSWORD` — данные начального администратора, создаваемого один раз;
- `AUTH_SESSION_HOURS` — срок действия сессии в часах;
- `AUTH_COOKIE_SECURE` — установите `true`, когда сайт работает через HTTPS.
- `S3_ENDPOINT`, `S3_REGION`, `S3_ACCESS_KEY`, `S3_SECRET_KEY`, `S3_BUCKET`, `S3_USE_SSL` — внешнее S3-совместимое хранилище документов.

Указанный S3 bucket должен быть создан до запуска приложения.

Ключ можно сгенерировать перед запуском:

```bash
export MONITOR_SECRET_KEY="$(openssl rand -base64 32)"
docker compose up --build -d
```

Без `MONITOR_SECRET_KEY` поиск, мониторинги и webhook работают, но сохранить Telegram token нельзя. Не меняйте ключ после создания Telegram-мониторингов: старые токены перестанут расшифровываться.

Для production замените учётные данные PostgreSQL и установите `ZAKUPKI_IGNORE_CERT_ERRORS=false`, если доверенный прокси не используется.

## Проверки

```bash
go test ./...
go vet ./...
docker compose config
```

Healthcheck доступен по адресу `GET /healthz`.

## Деплой

Продакшен разворачивается на `https://tender.airassvet.ru` отдельным скриптом:

```bash
export DEPLOY_SSH_PASSWORD='...'
python3 deploy.py
```

Скрипт собирает и передаёт Docker-образ, сохраняет PostgreSQL и документы в отдельных volumes, запускает приложение на локальном порту сервера `8103`, настраивает Nginx и выпускает сертификат Let's Encrypt. Рабочие секреты сохраняются на сервере в `/root/tender_radar/.env.runtime` с правами `600`.

## API мониторинга

- `POST /api/searches` — разовый поиск;
- `GET /api/runs` — история запусков;
- `GET|POST /api/monitors` — список и создание профилей;
- `PUT|PATCH|DELETE /api/monitors/{id}` — изменение, пауза/возобновление и удаление;
- `POST /api/monitors/{id}/run` — немедленный запуск;
- `POST /api/notifications/test` — тест webhook или Telegram.

API-ключи создаются в разделе «Управление» и передаются в заголовке `Authorization: Bearer <ключ>`. Сам ключ показывается только один раз. Закупки поддерживают пагинацию через `limit` и `offset`, а документы скачиваются через `GET /api/tenders/{id}/documents/{index}`.

## CLI

Отдельный CLI также сохранён:

```bash
go run ./cmd/zakupki-parser -query LLM -pages 1 \
  -database-url 'postgres://zakupki:zakupki@localhost:5432/zakupki?sslmode=disable'
```
