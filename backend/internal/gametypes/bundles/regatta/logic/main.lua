-- Regatta («Регата») game type logic (Lua 5.1 sandboxed runtime).
-- Round lifecycle: waiting -> running -> checking -> published -> next running.
-- Scores are derived from standard core attempts in views; plugin_state stores
-- only compact round/timer control data.

local settings_mod = require("modules.settings")
local state_mod = require("modules.state")
local results_mod = require("modules.results")

local game = {}

local TIMER_ID = "round_timer"

local function fail(ctx, message)
    ctx.fail(message)
end

local function load_state(ctx)
    local state = ctx.state.get()
    local ok, err = state_mod.validate(state)
    if not ok then
        fail(ctx, err or "Повреждённое состояние игры")
    end
    return state
end

local function load_settings(ctx)
    local raw = ctx.settings.get()
    local normalized = settings_mod.validate(raw)
    if not normalized then
        fail(ctx, "Повреждённые настройки игры")
    end
    return normalized
end

local function round_view(round)
    if not round then
        return nil
    end
    return {
        number = round.number,
        duration_seconds = round.duration_seconds,
        status = round.status,
        deadline_ms = round.deadline_ms,
        remaining_ms = round.remaining_ms,
        added_seconds = round.added_seconds,
        timer_revision = round.timer_revision,
        published = round.published,
        published_at_ms = round.published_at_ms,
    }
end

local function rounds_view(state)
    local out = {}
    for i = 1, #state.rounds do
        out[i] = round_view(state.rounds[i])
    end
    return out
end

local function schedule_timer(ctx, round, delay_ms, now)
    local delay_seconds = delay_ms / 1000
    if delay_seconds < 0 then
        delay_seconds = 0
    end
    ctx.timer.cancel(TIMER_ID)
    ctx.timer.after(delay_seconds, TIMER_ID, {
        round = round.number,
        timer_revision = round.timer_revision,
    })
end

local function start_round(ctx, state, settings, payload, via_next)
    local total = #state.rounds
    local current_number = tonumber(state.current_round) or 0
    local next_number

    if via_next then
        if current_number < 1 then
            fail(ctx, "Сначала начните первый раунд")
        end
        local current = state.rounds[current_number]
        if current.status ~= "published" then
            fail(ctx, "Сначала опубликуйте результаты текущего раунда")
        end
        next_number = current_number + 1
    else
        if current_number == 0 then
            next_number = 1
        else
            local current = state.rounds[current_number]
            if current.status ~= "published" then
                fail(ctx, "Раунд уже идёт или ещё не опубликован")
            end
            next_number = current_number + 1
        end
    end

    if next_number > total then
        fail(ctx, "Все раунды уже проведены")
    end
    local target = state.rounds[next_number]
    if target.status ~= "waiting" then
        fail(ctx, "Раунд уже был начат")
    end
    if type(payload) == "table" and payload.round ~= nil then
        if tonumber(payload.round) ~= next_number then
            fail(ctx, string.format("Ожидается раунд %d", next_number))
        end
    end

    local configured = settings.rounds[next_number]
    local duration = tonumber(configured and configured.duration_seconds) or tonumber(target.duration_seconds) or 60
    local now = ctx.time.now()

    target.status = "running"
    target.duration_seconds = duration
    target.deadline_ms = now + duration * 1000
    target.remaining_ms = 0
    target.added_seconds = 0
    target.published = false
    target.published_at_ms = 0
    target.timer_revision = (tonumber(target.timer_revision) or 0) + 1
    state.current_round = next_number
    state.phase = "playing"

    ctx.state.set(state)
    schedule_timer(ctx, target, duration * 1000, now)
    ctx.emit("round.started", {
        round = next_number,
        duration_seconds = duration,
        deadline_ms = target.deadline_ms,
    }, "public")
end

local function task_for_attempt(ctx, state, attempt)
    if type(attempt) ~= "table" then
        return nil, nil
    end
    local task = nil
    for _, candidate in ipairs(ctx.tasks.list()) do
        if candidate.id == attempt.task_id then
            task = candidate
            break
        end
    end
    if not task then
        return nil, nil
    end
    local meta = results_mod.map_task(task, #state.rounds)
    if not meta then
        return nil, nil
    end
    return meta, task
end

function game.on_create(ctx, input)
    local normalized, err = settings_mod.validate(input)
    if not normalized then
        fail(ctx, err or "Некорректные настройки игры")
    end
    ctx.settings.set(normalized)
    local state = state_mod.new(normalized)
    ctx.state.set(state)

    -- Exactly three tasks per round, provisioned through core stage API.
    for round_number = 1, normalized.round_count do
        local round_settings = normalized.rounds[round_number]
        for slot = 1, 3 do
            local key = settings_mod.TYPE_KEYS[slot]
            ctx.tasks.create({
                title = settings_mod.label(slot, round_number),
                position = (round_number - 1) * 3 + (slot - 1),
                max_score = round_settings.max_scores[key],
            })
        end
    end

    ctx.emit("game.initialized", {
        round_count = normalized.round_count,
    }, "presenters")
end

function game.on_restore(ctx)
    local state = load_state(ctx)
    local settings = load_settings(ctx)

    ctx.timer.cancel(TIMER_ID)

    if ctx.game.is_finished() or state.phase == "finished" then
        local changed = false
        if state.phase ~= "finished" then
            state.phase = "finished"
            changed = true
        end
        local finished_current = state_mod.current(state)
        if finished_current and (finished_current.status == "running" or finished_current.status == "paused") then
            finished_current.status = "checking"
            finished_current.deadline_ms = 0
            finished_current.remaining_ms = 0
            finished_current.timer_revision = (tonumber(finished_current.timer_revision) or 0) + 1
            changed = true
        end
        if changed then
            ctx.state.set(state)
        end
        return
    end

    local current = state_mod.current(state)
    if not current then
        return
    end

    if current.status == "running" then
        local now = ctx.time.now()
        local remaining = (tonumber(current.deadline_ms) or 0) - now
        if remaining > 0 then
            schedule_timer(ctx, current, remaining, now)
        else
            current.status = "checking"
            current.deadline_ms = 0
            current.remaining_ms = 0
            current.timer_revision = (tonumber(current.timer_revision) or 0) + 1
            ctx.state.set(state)
            ctx.emit("round.time_expired", { round = current.number, reason = "restore" }, "public")
        end
    elseif current.status == "paused" then
        -- Paused round is restored without a timer and keeps remaining_ms.
        local configured = settings.rounds[current.number]
        if configured then
            current.duration_seconds = configured.duration_seconds
        end
    end
    -- waiting/checking/published/completed rounds never restart automatically.
end

function game.on_action(ctx, action)
    if type(action) ~= "table" then
        fail(ctx, "Некорректное действие")
    end
    local action_type = action.type
    local payload = action.payload
    if type(payload) ~= "table" then
        payload = {}
    end

    local state = load_state(ctx)
    local settings = load_settings(ctx)

    if ctx.game.is_finished() or state.phase == "finished" then
        fail(ctx, "Игра завершена")
    end

    if action_type == "round.start" then
        start_round(ctx, state, settings, payload, false)
        return
    end

    if action_type == "round.next" then
        start_round(ctx, state, settings, payload, true)
        return
    end

    local current = state_mod.current(state)

    if action_type == "round.pause" then
        if not current or current.status ~= "running" then
            fail(ctx, "Пауза доступна только во время идущего раунда")
        end
        local now = ctx.time.now()
        local remaining = (tonumber(current.deadline_ms) or 0) - now
        if remaining <= 0 then
            fail(ctx, "Время раунда уже вышло")
        end
        current.status = "paused"
        current.remaining_ms = remaining
        current.deadline_ms = 0
        current.timer_revision = (tonumber(current.timer_revision) or 0) + 1
        ctx.timer.cancel(TIMER_ID)
        ctx.state.set(state)
        ctx.emit("round.paused", {
            round = current.number,
            remaining_ms = remaining,
        }, "public")
        return
    end

    if action_type == "round.resume" then
        if not current or current.status ~= "paused" then
            fail(ctx, "Продолжить можно только приостановленный раунд")
        end
        local remaining = tonumber(current.remaining_ms) or 0
        if remaining <= 0 then
            fail(ctx, "Не осталось времени для продолжения раунда")
        end
        local now = ctx.time.now()
        current.status = "running"
        current.deadline_ms = now + remaining
        current.remaining_ms = 0
        current.timer_revision = (tonumber(current.timer_revision) or 0) + 1
        ctx.state.set(state)
        schedule_timer(ctx, current, remaining, now)
        ctx.emit("round.resumed", {
            round = current.number,
            deadline_ms = current.deadline_ms,
        }, "public")
        return
    end

    if action_type == "round.extend" then
        if not current then
            fail(ctx, "Раунд ещё не начат")
        end
        if current.status == "published" then
            fail(ctx, "Нельзя продлить опубликованный раунд")
        end
        if current.status ~= "running" and current.status ~= "checking" then
            fail(ctx, "Продлить время можно только в идущем раунде или до публикации результатов")
        end
        local minutes = payload.minutes
        if type(minutes) ~= "number" or minutes ~= math.floor(minutes) or minutes < 1 or minutes > 1440 then
            fail(ctx, "Укажите целое число минут продления от 1 до 1440")
        end
        local now = ctx.time.now()
        local add_ms = minutes * 60000
        if current.status == "checking" then
            current.status = "running"
            current.deadline_ms = now + add_ms
            current.remaining_ms = 0
        else
            local base = tonumber(current.deadline_ms) or now
            if base < now then
                base = now
            end
            current.deadline_ms = base + add_ms
        end
        if (current.deadline_ms - now) / 1000 > 30 * 24 * 3600 then
            fail(ctx, "Слишком большое суммарное продление раунда")
        end
        current.added_seconds = (tonumber(current.added_seconds) or 0) + minutes * 60
        current.timer_revision = (tonumber(current.timer_revision) or 0) + 1
        ctx.state.set(state)
        schedule_timer(ctx, current, current.deadline_ms - now, now)
        ctx.emit("round.extended", {
            round = current.number,
            minutes = minutes,
            added_seconds = current.added_seconds,
            status = current.status,
            deadline_ms = current.deadline_ms,
        }, "public")
        return
    end

    if action_type == "round.finish" then
        if not current then
            fail(ctx, "Раунд ещё не начат")
        end
        if current.status == "published" then
            fail(ctx, "Раунд уже опубликован")
        end
        if current.status == "checking" then
            fail(ctx, "Раунд уже ожидает проверки")
        end
        if current.status ~= "running" and current.status ~= "paused" then
            fail(ctx, "Сейчас нет активного раунда")
        end
        current.status = "checking"
        current.deadline_ms = 0
        current.remaining_ms = 0
        current.timer_revision = (tonumber(current.timer_revision) or 0) + 1
        ctx.timer.cancel(TIMER_ID)
        ctx.state.set(state)
        ctx.emit("round.checking", {
            round = current.number,
            reason = "manual",
        }, "public")
        return
    end

    if action_type == "round.publish_results" then
        if not current then
            fail(ctx, "Раунд ещё не начат")
        end
        if current.status == "published" then
            fail(ctx, "Результаты раунда уже опубликованы")
        end
        if current.status ~= "checking" then
            fail(ctx, "Сначала завершите раунд и дождитесь проверки")
        end
        if type(payload) == "table" and payload.round ~= nil and tonumber(payload.round) ~= tonumber(current.number) then
            fail(ctx, string.format("Ожидается раунд %d", current.number))
        end
        local now = ctx.time.now()
        current.status = "published"
        current.published = true
        current.deadline_ms = 0
        current.remaining_ms = 0
        current.published_at_ms = now
        current.timer_revision = (tonumber(current.timer_revision) or 0) + 1
        if type(state.published_rounds) ~= "table" then
            state.published_rounds = {}
        end
        state.published_rounds[#state.published_rounds + 1] = current.number
        ctx.timer.cancel(TIMER_ID)
        local is_last = tonumber(current.number) == #state.rounds
        if is_last then
            state.phase = "finished"
            ctx.state.set(state)
            ctx.game.finish()
        else
            state.phase = "playing"
            ctx.state.set(state)
        end
        ctx.emit("round.published", {
            round = current.number,
            final = is_last,
        }, "public")
        return
    end

    fail(ctx, "Неизвестное действие: " .. tostring(action_type))
end

function game.on_attempt(ctx, attempt)
    if type(attempt) ~= "table" then
        return
    end
    local state = load_state(ctx)
    if ctx.game.is_finished() or state.phase == "finished" then
        fail(ctx, "Игра завершена: баллы больше не изменяются")
    end
    local meta, task = task_for_attempt(ctx, state, attempt)
    if not meta or not task then
        fail(ctx, "Задача не относится к раунду регаты")
    end
    local round = state.rounds[meta.round]
    if not round or (round.status ~= "checking" and round.status ~= "published") then
        fail(ctx, "Попытка не принята: баллы выставляются в проверке или после публикации раунда")
    end
    if attempt.outcome ~= "scored" then
        fail(ctx, "В регате не используются неудачные попытки")
    end
    local score = tonumber(attempt.score)
    local max_score = tonumber(task.max_score) or 0
    if score == nil or score ~= math.floor(score) or score < 0 or score > max_score then
        fail(ctx, string.format("Балл должен быть целым числом от 0 до %d", max_score))
    end

    state.scores_revision = (tonumber(state.scores_revision) or 0) + 1
    ctx.state.set(state)
    local audience = "presenters"
    if round.published then
        audience = "public"
    end
    ctx.emit("round.scores_changed", {
        round = meta.round,
        task_id = task.id,
        team_id = attempt.team_id,
        team_number = attempt.team_number,
        attempt_id = attempt.id,
        cancelled = false,
    }, audience)
end

function game.on_attempt_cancelled(ctx, attempt)
    if type(attempt) ~= "table" then
        return
    end
    local state = load_state(ctx)
    if ctx.game.is_finished() or state.phase == "finished" then
        fail(ctx, "Игра завершена: баллы больше не изменяются")
    end
    local meta, task = task_for_attempt(ctx, state, attempt)
    if not meta or not task then
        fail(ctx, "Задача не относится к раунду регаты")
    end
    local round = state.rounds[meta.round]
    if not round or (round.status ~= "checking" and round.status ~= "published") then
        fail(ctx, "Отмена попытки недоступна для этого раунда")
    end

    state.scores_revision = (tonumber(state.scores_revision) or 0) + 1
    ctx.state.set(state)
    local audience = "presenters"
    if round.published then
        audience = "public"
    end
    ctx.emit("round.scores_changed", {
        round = meta.round,
        task_id = task.id,
        team_id = attempt.team_id,
        team_number = attempt.team_number,
        attempt_id = attempt.id,
        cancelled = true,
    }, audience)
end

function game.on_timer(ctx, timer_id, data)
    if timer_id ~= TIMER_ID then
        return
    end
    local state = load_state(ctx)
    local current = state_mod.current(state)
    if not current or current.status ~= "running" then
        return
    end
    if type(data) ~= "table" then
        return
    end
    if tonumber(data.round) ~= tonumber(current.number) then
        ctx.log("warn", "stale round timer ignored: round mismatch")
        return
    end
    if tonumber(data.timer_revision) ~= tonumber(current.timer_revision) then
        ctx.log("warn", "stale round timer ignored: revision mismatch")
        return
    end
    local now = ctx.time.now()
    local deadline = tonumber(current.deadline_ms) or 0
    if deadline > now then
        -- Timer fired slightly early (e.g. clock adjustment): re-arm for remainder.
        schedule_timer(ctx, current, deadline - now, now)
        return
    end
    current.status = "checking"
    current.deadline_ms = 0
    current.remaining_ms = 0
    current.timer_revision = (tonumber(current.timer_revision) or 0) + 1
    ctx.timer.cancel(TIMER_ID)
    ctx.state.set(state)
    ctx.emit("round.time_expired", {
        round = current.number,
        reason = "timer",
    }, "public")
end

function game.on_core_event(ctx, event)
    if type(event) ~= "table" then
        return
    end
    local event_type = event.type
    if event_type == "task.created" or event_type == "task.deleted" then
        fail(ctx, "В регате фиксировано 3 задачи на раунд: добавлять и удалять задачи нельзя")
    end

    local state = load_state(ctx)
    if event_type == "game.finished" then
        local current = state_mod.current(state)
        local changed = false
        if state.phase ~= "finished" then
            state.phase = "finished"
            changed = true
        end
        if current and (current.status == "running" or current.status == "paused") then
            current.status = "checking"
            current.deadline_ms = 0
            current.remaining_ms = 0
            current.timer_revision = (tonumber(current.timer_revision) or 0) + 1
            changed = true
        end
        ctx.timer.cancel(TIMER_ID)
        if changed then
            ctx.state.set(state)
        end
    end
end

function game.on_settings_change(ctx, proposed)
    local state = load_state(ctx)
    if state.phase ~= "waiting" or (tonumber(state.current_round) or 0) ~= 0 then
        fail(ctx, "Настройки регаты нельзя менять после начала игры")
    end
    local normalized, err = settings_mod.validate(proposed)
    if not normalized then
        fail(ctx, err or "Некорректные настройки игры")
    end
    local current = load_settings(ctx)
    if normalized.round_count ~= current.round_count then
        fail(ctx, "Количество раундов нельзя изменить после создания игры")
    end
    for i = 1, current.round_count do
        for _, key in ipairs(settings_mod.TYPE_KEYS) do
            if normalized.rounds[i].max_scores[key] ~= current.rounds[i].max_scores[key] then
                fail(ctx, "Максимальные баллы задач нельзя изменить после создания игры")
            end
        end
    end
    for i = 1, current.round_count do
        state.rounds[i].duration_seconds = normalized.rounds[i].duration_seconds
    end
    ctx.settings.set(normalized)
    ctx.state.set(state)
end

local function base_view(ctx)
    local state = load_state(ctx)
    local settings = settings_mod.validate(ctx.settings.get())
    if not settings then
        fail(ctx, "Повреждённые настройки игры")
    end
    local current = state_mod.current(state)
    local derived = results_mod.build(ctx, state)
    local finished = ctx.game.is_finished()
    local phase = state.phase
    if finished and phase ~= "finished" then
        phase = "finished"
    end
    local all_published = derived.all_published
    return {
        schema_version = 1,
        phase = phase,
        finished = finished,
        current_round = tonumber(state.current_round) or 0,
        round_count = #state.rounds,
        now_ms = ctx.time.now(),
        round = round_view(current),
        rounds = rounds_view(state),
        settings = settings,
        tasks = derived.tasks,
        published_rounds = derived.published_rounds,
        teams = derived.teams,
        final_places = derived.final_places,
        all_published = all_published,
    }
end

function game.get_class_view(ctx)
    return base_view(ctx)
end

function game.get_presenter_view(ctx)
    local view = base_view(ctx)
    local state = load_state(ctx)
    local current = state_mod.current(state)
    local total = #state.rounds
    local current_number = tonumber(state.current_round) or 0
    local finished = view.finished or state.phase == "finished"
    local status = current and current.status or "waiting"
    local can_start_next = not finished and current_number < total and
        ((current_number == 0 and state.phase == "waiting") or (current and current.status == "published"))
    local can_next = not finished and current_number >= 1 and current_number < total and current and current.status == "published"
    local can_pause = not finished and status == "running"
    local can_resume = not finished and status == "paused"
    local can_extend = not finished and (status == "running" or status == "checking")
    local can_finish = not finished and (status == "running" or status == "paused")
    local can_publish = not finished and status == "checking"

    view.current_round_status = status
    view.next_round = (current_number < total) and (current_number + 1) or nil
    view.actions = {
        { type = "round.start", title = "Начать раунд", enabled = can_start_next },
        { type = "round.next", title = "Начать следующий раунд", enabled = can_next },
        { type = "round.pause", title = "Пауза", enabled = can_pause },
        { type = "round.resume", title = "Продолжить", enabled = can_resume },
        { type = "round.extend", title = "Продлить", enabled = can_extend },
        { type = "round.finish", title = "Завершить раунд", enabled = can_finish },
        { type = "round.publish_results", title = "Показать результаты", enabled = can_publish },
    }
    return view
end

return game
