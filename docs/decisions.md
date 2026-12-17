# Принятые технические решения и допущения (MVP)

Документ фиксирует решения, принятые там, где архитектурные документы оставляли открытые места.
Все решения консервативны и могут быть изменены; каждое из них локализовано в коде.

## Аутентификация и сессии

- OIDC Authorization Code Flow + PKCE (S256), discovery через `OIDC_ISSUER`, проверка ID-token (подпись, issuer, audience, nonce).
- Пользовательская сессия — случайный opaque-токен в HttpOnly cookie `mg_session` (SameSite=Lax,
  Secure настраивается `COOKIE_SECURE`). В БД хранится SHA-256 хеш токена, срок жизни `SESSION_TTL_HOURS`.
- Группы берутся из claim `OIDC_GROUPS_CLAIM` (по умолчанию `groups`) при входе и сохраняются в `users.groups`.
  Администратор — пользователь, у которого в группах есть `ADMIN_GROUP`.
- Для локальной разработки/тестов без Authentik предусмотрен режим `DEV_AUTH=true`
  (`POST /api/auth/dev-login`). В production-подобном compose он выключен. Реальный OIDC-путь
  реализован полностью и проверяется интеграционным тестом с поддельным OIDC-provider.
- CSRF: cookie SameSite=Lax + проверка заголовка `Origin` (если он есть) на mutation-запросах.

## Игры и ссылки

- `class`-ссылка: `/game/{id}/class` (без секрета, анонимно).
- `presenter`-ссылка: `/game/{id}/host` (ID игры + OIDC + подтверждённое членство ведущего).
  Любой авторизованный пользователь, открывший presenter-ссылку, видит кнопку запроса доступа;
  существующий ведущий подтверждает или отклоняет запрос.
- Создатель фиксируется в `game_presenters.role = 'creator'` (частичный уникальный индекс).
- Завершённая игра (`finished = true`) доступна только для чтения: все mutation-эндпоинты ведущего,
  включая действия, попытки, задачи, настройки, state-редактор и материалы, отвечают `409 game_finished`.
  Lua-таймеры и очередь runtime при этом не останавливаются.
- Завершение вручную вызывает `on_core_event` с событием `game.finished` в той же транзакции
  (ошибка Lua откатывает завершение). Lua может завершить игру сам через `ctx.game.finish()`.
- Деактивация типа запрещает создание новых игр, существующие игры продолжают работать.
- При обновлении логики (`manifest.version`) при старте для игры выполняется `on_restore` новой версией.
  Если он падает — state не изменяется, игра получает `runtime_error` с диагностикой; ведущий может
  исправить state JSON-редактором и нажать «Пересоздать runtime» (`POST /api/games/{id}/runtime/retry`),
  что заново создаёт `LState` и вызывает `on_restore`. Автоматического `on_migrate` в MVP нет.

## Команды, задачи, группы

- `team_count` задаётся при создании (1..100) и меняется через `PUT /teams/count`.
  Строки команд создаются один раз и переиспользуются: уменьшение деактивирует, увеличение активирует
  прежние строки с прежними ID.
- Группа по умолчанию создаётся при создании игры (`is_default = true`), её нельзя удалить.
  При удалении группы её задачи (включая мягко удалённые) переносятся в группу по умолчанию.
- Названия задач и групп не уникальны.
- Перемещение задачи между группами и переименования — визуальные операции (Lua не вызывается).
- Мягко удалённую задачу нельзя выбрать для новой попытки; её история сохраняется.

## Core events для Lua (`on_core_event`)

Типы: `teams.count_changed`, `task.created`, `task.deleted`, `group.created`, `group.deleted`,
`game.finished`. Если callback `on_core_event` отсутствует — событие просто не обрабатывается логикой.
Если callback вернул бизнес-отказ (`ctx.fail`) или техническую ошибку — изменение общей сущности
откатывается целиком (включая запись сущности, state, событий и outbox).
Переименования и операции с материалами в Lua не отправляются.

## Попытки

- Тело запроса: `team_id`, `task_id`, `score` (абсолютное число), `outcome` (`scored` | `failed`),
  `payload` (JSON-объект, необязательно), `action_id` (строка, необязательно; также принимается
  заголовок `Idempotency-Key`). Для `failed` балл сохраняется как передан (UI передаёт 0),
  исход фиксируется отдельным полем `outcome`. Повтор с тем же `action_id` возвращает существующую
  попытку без повторного вызова Lua.
- Отмена: `POST /attempts/{id}/cancel` c необязательными `reason` и `action_id`. Повторная отмена
  того же attempt идемпотентна (возвращает текущее состояние); отмена уже отменённой попытки с другим
  `action_id` — `409 attempt_already_cancelled`.
- Попытка невозможна для неактивной команды, удалённой задачи и завершённой игры.

## Материалы и файлы

- Материал: `target_type` ∈ `game` | `group` | `task`, `body` (Markdown/LaTeX), файлы прикрепляются
  к материалу (несколько изображений на материал).
- Разрешённые типы файлов: PNG, JPEG, WebP. Тип определяется по содержимому (sniffing + декодирование
  заголовка изображения), а не по расширению/заголовку клиента. Лимиты: `MAX_UPLOAD_BYTES` на файл
  (по умолчанию 10 МиБ), `MAX_UPLOAD_FILES` файлов за запрос (по умолчанию 5).
- Файлы хранятся под случайными именами (UUID) в `STORAGE_DIR/<game_id>/`; оригинальное имя только
  в БД. Отдача — только через presenter-защищённый `GET /api/games/{id}/files/{fid}` с
  `X-Content-Type-Options: nosniff` и `Content-Security-Policy: default-src 'none'`.
- В class API/WS материалы не попадают никогда. Lua-контекст материалы не видит.

## Lua runtime, ctx и лимиты

- Один `LState` на игру, один actor-goroutine на игру; все вызовы Lua (включая view-callbacks и
  `on_timer`) выполняются в очереди actor. Разные игры параллельны.
- Открыты только `base`, `table`, `string`, `math`; удалены `dofile`, `loadfile`, `loadstring`, `load`,
  `module`, `collectgarbage`, `newproxy`, `getfenv`, `setfenv`, `print`, `string.dump`; `io`, `os`,
  `debug`, `package` не открываются. Свой `require(name)` загружает только Lua-модули пакета
  (`logic/<name>.lua` или `logic/modules/<name>.lua`), с кешированием; каждый модуль получает
  окружение с `__index` на глобалы (модули не могут засорять общий `_G`).
- Таймаут callback — `LUA_TIMEOUT_MS` (по умолчанию 2000 мс) через context GopherLua.
- Лимиты: state ≤ `LUA_MAX_STATE_BYTES` (1 МиБ), одно событие ≤ `LUA_MAX_EVENT_BYTES` (64 КиБ),
  событий на callback ≤ `LUA_MAX_EVENTS` (100), таймеров на игру ≤ `LUA_MAX_TIMERS` (100),
  payload action ≤ `LUA_MAX_ACTION_BYTES` (64 КиБ). Глубина JSON ≤ 64; циклы, функции, userdata
  запрещены. Пер-сессионного лимита памяти в GopherLua нет (ограничение процесса ОС).
- Lua-ошибки: бизнес-отказ через `ctx.fail(message)` → HTTP 422 `rejected`, безопасное сообщение
  пользователю; любая иная ошибка/таймаут → HTTP 500 `lua_error` с общим текстом, подробности в лог.
  В обоих случаях staged state/settings/events/timers отбрасываются.
- `ctx` дополнительно к контракту: `ctx.fail(message)`, `ctx.game.finish()`, `ctx.game.is_finished()`,
  `ctx.time.now()` (unix ms), `ctx.teams.list()`, `ctx.tasks.list()`, `ctx.task_groups.list()`.
- Lua-таблица → JSON: непустая таблица с ключами строго 1..n подряд → массив; пустая таблица → `{}`;
  остальные (включая смешанные) → объект (числовые ключи становятся строками). JSON `null` → `nil`.
- Возврат callback: для `get_class_view` / `get_presenter_view` — таблица (иначе `{}`); для
  `on_action` — необязательный результат, возвращается клиенту в поле `result`; прочие возвраты
  игнорируются. Отсутствие необязательного callback равносильно успешному no-op; исключения:
  `on_create`, `get_class_view` обязательны; `on_action` без callback → 422; `on_settings_change`
  без callback или без вызова `ctx.settings.set` → 422.
- `ctx.settings.set` разрешён только в `on_create` и `on_settings_change`.
- Таймеры: `ctx.timer.after(delay, timer_id, data?)` — одноразовый, `delay` в секундах (0..30 дней);
  повторный `after` с тем же id заменяет таймер; `ctx.timer.cancel(timer_id)` отменяет. Операции
  применяются после commit; срабатывание таймера лишь ставит задачу в очередь actor. Расписание — не
  источник истины, после рестарта восстанавливается через `on_restore`.
- События Lua: `ctx.emit(type, data?, audience?)`, audience по умолчанию `internal`; типы событий
  и аудитории валидируются. В outbox попадают только `public`/`presenters`; `internal` хранится
  только в журнале и браузеру не отправляется.

## Транзакции

- Lua всегда выполняется вне SQL-транзакции. После успеха открывается короткая транзакция:
  `SELECT ... FOR UPDATE` строки игры, CAS по `state_revision`, запись сущностей/попытки, state,
  revision, `game_events`, `event_outbox`; commit. Затем применяются таймеры и уведомляется outbox.
- `state_revision` увеличивается на 1 при каждом успешном изменении `plugin_state`, `settings`
  или `finished`; если ничего из этого не изменилось, ревизия остаётся прежней.
- Outbox-диспетчер раз в 500 мс (и по уведомлению после commit) читает неопубликованные записи,
  отправляет их в WebSocket-hub по audience и помечает опубликованными.
- Идемпотентность: попытки/отмены — уникальный `action_id` в рамках игры; прочие mutation-запросы
  ведущего поддерживают заголовок `Idempotency-Key` (таблица `idempotency_keys`, ключ =
  пользователь + метод + путь + ключ; повтор возвращает сохранённый ответ).

## WebSocket, presence, блокировки

- Эндпоинт `GET /api/ws?game_id=...&role=class|presenter&tab_id=...`. Class не требует сессии;
  presenter требует cookie сессии и членства в ведущих (проверяется до upgrade).
- `tab_id` генерируется вкладкой (sessionStorage) и живёт до закрытия вкладки. Повторное подключение
  с тем же `user_id + tab_id` закрывает предыдущее соединение (его блокировки снимаются).
- Heartbeat прикладного уровня: сервер шлёт в `hello` интервал пинга; клиент шлёт `{type:"ping"}`,
  сервер отвечает `pong`. Если от клиента нет сообщений дольше `WS_HEARTBEAT_TIMEOUT` (40 с),
  соединение закрывается. Закрытие/разрыв соединения снимает все блокировки его владельца.
- Блокировка: ключ `(game_id, task_id, team_id)`, владелец `(presenter_id, tab_id)`, хранится
  в памяти единственного экземпляра backend. Сообщения: `lock.acquire`/`lock.release` от клиента,
  `lock.result` и полный снимок `locks` всем presenter-подключениям при изменении. Снимок `presence`
  (список подключённых вкладок ведущих) отправляется только presenter-подключениям.
- События: class получает только `public`; presenter — `public` и `presenters`; `internal` — никогда.
  После reconnect клиент заново получает view по HTTP (WS не гарантирует доставку пропущенного).

## HTTP / фронтенд

- Один Go-сервис раздаёт API и WS; статику frontend раздаёт nginx (reverse proxy `/api/` → core,
  включая Upgrade для `/api/ws`).
- UI без тяжёлой библиотеки компонентов: собственные стили; Markdown — `marked` + `DOMPurify`,
  LaTeX — `katex` (рендер без исполнения arbitrary HTML).
- Экран завершённой игры — тот же class-маршрут в режиме чтения с баннером «Игра завершена».
- Стандартные вкладки ведущего: `game` (основная область типа игры), `scoring` (оценивание,
  всегда вторая после «Игра»), `history`, `presenters`, `settings`, `state`. Manifest может
  добавлять (`append`), заменять (`replace-default`) и удалять (`remove-default`) стандартные
  вкладки. Для universal-оценивания вкладка `scoring` показывает встроенный
  `UniversalScoringTab`; custom-тип может заменить её своим компонентом.
- `Idempotency-Key` для попыток/действий генерируется клиентом (UUID) на каждое нажатие.

## Инфраструктура

- Authentik считается внешним OIDC-провайдером (в compose не входит). В `dev.compose.yaml`
  включён `DEV_AUTH=true` для локального входа без Authentik; `compose.yaml` требует настроенный OIDC.
- Миграции — встроенные SQL-файлы `backend/migrations`, применяются при старте (`MIGRATE_ON_START=true`)
  и доступны отдельной командой `server migrate`.
- Генерация реестров типов: `backend/cmd/genregistry` (Go bundles + embed) и
  `scripts/gen-frontend-registry.mjs` (TS registry); оба запускаются в Dockerfile и `make generate`.
- Сборка образов идёт из корня репозитория (`backend/Dockerfile`, `frontend/Dockerfile`);
  `.dockerignore` исключает `.env`, `node_modules`, `dist`, `docs` и данные.
- Nginx раздаёт SPA с fallback на `index.html`, проксирует `/api/` (включая WebSocket upgrade)
  на `backend:8080`, отдаёт `/healthz`. Upstream резолвится через DNS-сервер контейнера
  (entrypoint-скрипт `deploy/nginx/40-mg-config.sh` подставляет nameserver из `/etc/resolv.conf`
  в `resolver` и используется `proxy_pass` с переменной), чтобы прокси переживал перезапуск
  backend-контейнера со сменой IP (выявлено при проверке podman-compose).
  В backend передаётся исходный `Host` заголовка вместе с портом (`$http_host`), иначе
  проверка Origin (`Origin: http://localhost:8080` против `Host: localhost`) отклоняла
  mutation-запросы из браузера через nginx с `403 invalid_origin`.
- Compose-проекты: `dev.compose.yaml` (`name: math-games-dev`, `DEV_AUTH=true`, порты 8080 UI и
  8081 backend, отдельные volumes `*_dev`), `compose.yaml` (`name: math-games`, `DEV_AUTH=false`
  по умолчанию, наружу только UI-порт, volumes `pgdata`/`uploads`). Оба файла используют
  healthcheck'и PostgreSQL (`pg_isready`), backend (`/api/health`) и frontend (`/healthz`).
- Бэкап: `pg_dump` (plain SQL с `--clean --if-exists`) + `podman volume export` тома uploads;
  цель `make backup` (по умолчанию dev, `COMPOSE_FILE=compose.yaml` для prod).

## Тестирование

- Юнит-тесты: `internal/luaengine` (sandbox, конвертация JSON, лимиты, таймеры, ошибки),
  `internal/realtime` (маршрутизация аудиторий, локи, reconnect, presence),
  `internal/gametypes` (manifest и embedded-бандлы).
- Интеграционные тесты (`internal/httpapi/integration_test.go`) требуют `TEST_DATABASE_URL`
  (иначе `t.Skip`), пересоздают схему `public`, применяют миграции и поднимают реальный `httptest`-сервер.
  Покрыты: полный сценарий игры, права/роли, команды/задачи/группы, материалы и файлы,
  попытки/отмена/идемпотентность, откат Lua-ошибок, настройки, state-аудит, завершение игры,
  WebSocket (аудитории, локи, heartbeat), рестарт runtime и таймеры, админка типов,
  OIDC-поток с поддельным провайдером (discovery, JWKS, PKCE, ID-token, сессия, logout).

## Остающиеся вопросы к продукту (не блокировали MVP)

1. Нужен ли отдельный OIDC-провайдер Authentik в compose или он всегда внешний?
2. Точные лимиты файлов/квоты и интервалы heartbeat (сейчас конфигурируемы, значения по умолчанию выше).
3. Нужен ли `on_migrate` для обновления state между версиями логики (сейчас только ручное восстановление).
4. Нужна ли уникальность отображаемых названий задач/групп (сейчас не проверяется).
5. Стоит ли ограничивать память Lua-сессии на уровне ОС/процесса.
