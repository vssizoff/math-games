# Math Games — платформа математических командных игр (MVP)

Платформа для проведения командных математических игр: ведущие создают игру из
подключаемого типа (`game-types/<id>`), ученики открывают анонимную class-ссылку,
ведущие — presenter-ссылку (OIDC + подтверждение доступа). Ядро — один Go-сервис
(GopherLua runtime, PostgreSQL/JSONB, WebSocket), frontend — Vue 3 + TypeScript + Vite.

Архитектурные документы:

1. [Архитектура ядра](01-core-architecture.md)
2. [Контракт игрового типа](02-game-type-contract.md)
3. [Архитектура frontend](03-frontend-architecture.md)
4. [Промпт coding-агенту](04-agent-prompt.md)
5. [Принятые решения и допущения](docs/decisions.md)

## Быстрый старт (dev, без Authentik)

Требуется `podman` и `podman-compose`.

```bash
cp .env.example .env   # если .env ещё нет; для dev можно оставить DEV_AUTH=true
podman-compose -f dev.compose.yaml up -d --build --force-recreate
```

После запуска:

- UI: <http://localhost:8080>
- API health: <http://localhost:8080/api/health>
- backend напрямую (dev): <http://localhost:8081/api/health>

В dev-режиме (`DEV_AUTH=true`) доступен локальный вход без OIDC:

```bash
curl -s -c cookies.txt -X POST http://localhost:8080/api/auth/dev-login \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","display_name":"Администратор","admin":true}'

# Админ регистрирует/активирует тип игры example-game
curl -s -b cookies.txt -X PUT http://localhost:8080/api/admin/game-types/example-game \
  -H 'Content-Type: application/json' -d '{"scoring_mode":"universal","active":true}'

# Создать игру
curl -s -b cookies.txt -X POST http://localhost:8080/api/games \
  -H 'Content-Type: application/json' \
  -d '{"name":"Разминка","type_id":"example-game","team_count":3,"settings":{"rounds":3,"round_duration":60,"penalty":5}}'
```

Полученные ссылки:

- `/game/{id}/class` — анонимный экран класса (только `public` события, без материалов/state);
- `/game/{id}/host` — экран ведущего (OIDC-сессия + членство; любой авторизованный может
  запросить доступ, ведущий подтверждает).

Активация типа игры через админку обязательна: по умолчанию встроенные типы регистрируются
в БД как неактивные и не видны в публичном `GET /api/game-types`, пока админ не включит их.

## Production-подобный запуск (OIDC / Authentik)

Authentik — внешний OIDC-провайдер, в compose не входит. Создайте OIDC-приложение
(Confidential client, Authorization Code + PKCE):

- Redirect URI: `<PUBLIC_BASE_URL>/api/auth/callback`
- Scopes: `openid profile email groups` (группы должны приходить в claim `OIDC_GROUPS_CLAIM`,
  по умолчанию `groups`; доступ администратора определяется группой `ADMIN_GROUP`)

В `.env` задайте production-значения (`DEV_AUTH=false`, `COOKIE_SECURE=true`,
`OIDC_ISSUER`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET`, `OIDC_REDIRECT_URL`, пароль БД)
и запустите:

```bash
podman-compose -f compose.yaml up -d --build --force-recreate
```

Если `DEV_AUTH=false` и `OIDC_ISSUER` не задан, backend завершится с ошибкой конфигурации.
При HTTPS-терминации перед nginx используйте `COOKIE_SECURE=true` и корректный
`OIDC_REDIRECT_URL` / `PUBLIC_BASE_URL`.

Остановка:

```bash
podman-compose -f dev.compose.yaml down
podman-compose -f compose.yaml down
```

Данные хранятся в именованных podman-томах (`pgdata`/`uploads` для `compose.yaml`,
`math-games-dev_pgdata_dev`/`math-games-dev_uploads_dev` для `dev.compose.yaml`).
`down` без `-v` тома не удаляет.

## Переменные окружения

Все переменные читаются backend из окружения (`backend/internal/config/config.go`),
compose подставляет значения из `.env` (не коммитится; шаблон — `.env.example`).
`DATABASE_URL` в compose собирается из `POSTGRES_*` (пароль должен быть URL-safe).

| Переменная | По умолчанию | Назначение |
|---|---|---|
| `APP_ENV` | `development` | Окружение (`development` / `production` / `test`) |
| `HTTP_PORT` | `8080` | Внешний порт frontend (nginx) в compose |
| `PUBLIC_BASE_URL` | пусто | Публичный базовый URL (без завершающего `/`) |
| `LOG_LEVEL` | `info` | `debug` / `info` / `warn` / `error` |
| `DATABASE_URL` | — (обязательна) | Строка подключения PostgreSQL (`postgres://...`) |
| `MIGRATE_ON_START` | `true` | Применять встроенные миграции при старте backend |
| `AUTO_RESTORE` | `true` | Восстанавливать runtime всех игр при старте (`on_restore`) |
| `POSTGRES_DB/USER/PASSWORD` | `mathgames`/`mathgames`/— | Параметры БД для compose |
| `STORAGE_DIR` | `./data/files` (`/data/files` в контейнере) | Каталог файлов на volume |
| `MAX_UPLOAD_BYTES` | `10485760` (10 МиБ) | Максимальный размер одного изображения |
| `MAX_UPLOAD_FILES` | `5` | Максимум файлов за один запрос загрузки |
| `MAX_MATERIAL_BODY_BYTES` | `1048576` (1 МиБ) | Максимальный размер текста материала |
| `DEV_AUTH` | `false` | Разрешить `POST /api/auth/dev-login` (только dev/test!) |
| `ADMIN_GROUP` | `admins` | Группа OIDC для администраторов типов игр |
| `COOKIE_SECURE` | `false` | Флаг `Secure` у session-cookie (в prod `true`) |
| `SESSION_TTL_HOURS` | `336` | Время жизни сессии |
| `SESSION_COOKIE_NAME` | `mg_session` | Имя HttpOnly cookie сессии |
| `AUTH_ALLOWED_ORIGINS` | пусто | Доп. разрешённые Origin для mutation-запросов (через запятую) |
| `OIDC_ISSUER` | пусто | Issuer OIDC (URL discovery) |
| `OIDC_CLIENT_ID` | пусто | Client ID |
| `OIDC_CLIENT_SECRET` | пусто | Client Secret |
| `OIDC_REDIRECT_URL` | пусто | Redirect URI (`<base>/api/auth/callback`) |
| `OIDC_SCOPES` | `openid profile email groups` | Запрашиваемые scopes |
| `OIDC_GROUPS_CLAIM` | `groups` | Claim с группами пользователя |
| `OIDC_DISCOVERY_TIMEOUT_SECONDS` | `10` | Таймаут discovery-запроса к провайдеру |
| `WS_HEARTBEAT_INTERVAL_SECONDS` | `15` | Интервал серверных `ping` в WebSocket |
| `WS_HEARTBEAT_TIMEOUT_SECONDS` | `40` | Таймаут отсутствия сообщений от клиента (снимает локи) |
| `LUA_TIMEOUT_MS` | `2000` | Таймаут одного Lua callback |
| `LUA_MAX_STATE_BYTES` | `1048576` | Лимит размера JSON state |
| `LUA_MAX_EVENT_BYTES` | `65536` | Лимит одного события Lua |
| `LUA_MAX_EVENTS` | `100` | Лимит событий на один callback |
| `LUA_MAX_TIMERS` | `100` | Лимит активных таймеров на игру |
| `LUA_MAX_ACTION_BYTES` | `65536` | Лимит payload действия |
| `LUA_MAX_TIMER_DELAY_SECONDS` | `2592000` | Максимальная задержка таймера (30 дней) |

Для локального `npm run dev` используется `VITE_API_PROXY` (по умолчанию
`http://127.0.0.1:8080`) — только для Vite dev server.

## Миграции

SQL-миграции встроены в бинарник (`backend/migrations`, `//go:embed *.sql`) и применяются
в лексикографическом порядке; каждая в своей транзакции с записью в `schema_migrations`.

- Автоматически при старте backend при `MIGRATE_ON_START=true`.
- Вручную: `make migrate` (в работающем dev-контейнере) или
  `podman-compose -f dev.compose.yaml exec backend /usr/local/bin/server migrate`.

## Типы игр и сборка

Тип игры лежит в `game-types/<type-id>/`:

```
game-types/example-game/
├── manifest.json          # id, name, version, logic, frontend, scoring, tabs
├── logic/
│   ├── main.lua           # callbacks on_create, on_action, on_attempt, ...
│   └── modules/*.lua      # чистые Lua-модули, доступные через require()
└── frontend/
    ├── Class.vue
    ├── Presenter.vue
    ├── Settings.vue
    └── tabs/...
```

Реестры генерируются детерминированно из `game-types/`:

- Go: `backend/cmd/genregistry` копирует `manifest.json` и `logic/**` в
  `backend/internal/gametypes/bundles/` и генерирует `registry_gen.go` (`go:embed`)
  — Lua встраивается в единственный Go-бинарник.
- Frontend: `scripts/gen-frontend-registry.mjs` генерирует
  `frontend/src/generated/game-types.ts` со статическими импортами Vue-компонентов
  (один Vite build).

Оба генератора запускаются в Dockerfile'ах и доступны локально:

```bash
make generate
```

После изменения `game-types/` перезапустите сборку (`--build --force-recreate`).
Администрирование типов во время работы: вкладка «Типы игр» в UI (для администраторов)
или API `GET /api/admin/game-types`, `PUT /api/admin/game-types/{type_id}` с
`{"scoring_mode": "universal|custom", "active": true|false}`. Удаления типа нет;
деактивация запрещает создание новых игр, но не ломает существующие. При несовместимом
state после обновления логики игра получает `runtime_error`, state не перезаписывается;
ведущий исправляет state в редакторе и нажимает «Пересоздать runtime»
(`POST /api/games/{id}/runtime/retry`).

Администратор может безвозвратно удалить завершённую игру кнопкой «Удалить» на
странице «Завершённые» или через `DELETE /api/games/{id}`. Удаление останавливает
runtime и таймеры, закрывает WebSocket-подключения игры, каскадно удаляет её данные
из БД и очищает каталог загруженных файлов; активные игры удалить нельзя.

## Тесты

Go-тесты (юнит + интеграционные; интеграционные пропускаются без `TEST_DATABASE_URL`):

```bash
# Юнит-тесты (luaengine, realtime hub, registry)
cd backend && go test ./... -count=1

# Все тесты с PostgreSQL (интеграционные: API, БД, WS, OIDC-поток, рестарт runtime)
# Поднимите тестовую БД, например:
podman run -d --name mg-test-db -e POSTGRES_PASSWORD=test \
  -e POSTGRES_DB=mathgames_test -p 55432:5432 postgres:16-alpine
cd backend && TEST_DATABASE_URL='postgres://postgres:test@localhost:55432/mathgames_test?sslmode=disable' \
  go test ./... -count=1 -timeout 180s

# Проверка типов frontend + production-сборка
cd frontend && npm ci && npm run build
```

Интеграционные тесты (`backend/internal/httpapi/integration_test.go`) покрывают:
основной сценарий игры, права/роли, команды/группы/задачи, материалы и загрузку
PNG/отказ фейковых файлов, попытки/отмену/идемпотентность, откат при ошибке Lua,
настройки, ручное редактирование state с аудитом, завершение игры (read-only) и её
удаление администратором,
WebSocket-маршрутизацию аудиторий, блокировки/presence/heartbeat-timeout,
восстановление runtime и таймеров после рестарта, админку типов и полный
OIDC Authorization Code + PKCE поток с поддельным OIDC-провайдером.

## Health checks

- Backend: `GET /api/health` — проверяет подключение к PostgreSQL, возвращает
  `{"status":"ok","database":"ok",...}`; используется в `HEALTHCHECK` контейнера.
- Nginx/frontend: `GET /healthz` — `200 ok`; `/api/*` проксируется на `backend:8080`,
  включая WebSocket upgrade для `/api/ws`.
- PostgreSQL: `pg_isready`.

Проверка вручную:

```bash
curl -fsS http://localhost:8080/api/health
curl -fsS http://localhost:8080/healthz
```

## Бэкап и восстановление

Бэкап состоит из дампа PostgreSQL и архива файлового volume (`STORAGE_DIR`).

```bash
# Дамп БД (dev-стек; для prod замените файл compose)
podman-compose -f dev.compose.yaml exec -T db \
  sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists' > db.sql

# Экспорт volume с загруженными файлами
podman volume export math-games-dev_uploads_dev > uploads.tar
# либо, если имя тома отличается:
podman volume ls --format '{{.Name}}' | grep uploads
```

Восстановление:

```bash
# Остановить backend/frontend, поднять только БД
podman-compose -f dev.compose.yaml up -d db

# Восстановить БД (чистый запуск миграций создаст схему, дамп применится поверх)
podman-compose -f dev.compose.yaml exec -T db \
  sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB"' < db.sql

# Восстановить файлы в новый volume
podman volume create math-games-dev_uploads_dev
podman volume import math-games-dev_uploads_dev uploads.tar

# Запустить стек
podman-compose -f dev.compose.yaml up -d
```

Также доступна цель `make backup` (по умолчанию для dev; `make backup COMPOSE_FILE=compose.yaml`
для prod).

## Структура проекта

```
backend/                 Go backend (единственный сервис)
  cmd/server/            запуск HTTP/WS сервера, подкоманда migrate
  cmd/genregistry/       генерация Go-реестра и embed Lua-бандлов
  internal/auth/         OIDC (PKCE), сессии, dev-login
  internal/config/       переменные окружения
  internal/db/           пул pgx и применение миграций
  internal/gametypes/    манифесты, валидация, встроенные бандлы (генерируются)
  internal/luaengine/    GopherLua sandbox, ctx API, конвертация JSON
  internal/runtime/      actor на игру, транзакции/CAS, таймеры, восстановление
  internal/service/      доменные операции, права, материалы, попытки, outbox
  internal/httpapi/      REST API и WebSocket
  internal/realtime/     hub: presence, блокировки, аудитории событий
  internal/storage/      локальное файловое хранилище и проверка типа файлов
  migrations/            встроенные SQL-миграции
frontend/                Vue 3 + TS + Vite
game-types/example-game/ эталонный тип игры (Lua + Vue)
deploy/nginx/            SPA fallback, reverse proxy /api + WS (dynamic DNS), /healthz
scripts/                 генератор frontend-реестра типов
docs/decisions.md        принятые решения и допущения
compose.yaml             production-подобный стек (OIDC, DEV_AUTH=false)
dev.compose.yaml         dev-стек (DEV_AUTH=true)
```
