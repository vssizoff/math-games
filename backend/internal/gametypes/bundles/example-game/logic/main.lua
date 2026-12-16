-- Example game type logic (Lua 5.1 sandboxed runtime).
-- Demonstrates: on_create, on_restore, on_action, on_attempt,
-- on_attempt_cancelled, on_timer, on_core_event, on_settings_change and views.

local scoring = require("modules.scoring")
local rounds = require("modules.rounds")

local game = {}

local function new_state(settings)
    return {
        phase = "idle",
        round = 0,
        rounds_total = settings.rounds,
        scores = {},
        applied = {},
        deadline_ms = 0,
    }
end

local function score_rows(ctx, state, include_inactive)
    local rows = {}
    local scores = state.scores
    if type(scores) ~= "table" then scores = {} end
    for _, team in ipairs(ctx.teams.list()) do
        if include_inactive or team.active then
            rows[#rows + 1] = {
                team_id = team.id,
                team_number = team.number,
                active = team.active,
                score = tonumber(scores[team.id]) or 0,
            }
        end
    end
    return rows
end

function game.on_create(ctx, settings)
    local normalized, err = rounds.validate_settings(settings, 0)
    if not normalized then
        ctx.fail(err or "Некорректные настройки игры")
    end
    ctx.settings.set(normalized)
    ctx.state.set(new_state(normalized))
    ctx.emit("game.initialized", {
        rounds = normalized.rounds,
        round_duration = normalized.round_duration,
        penalty = normalized.penalty,
    }, "presenters")
end

function game.on_restore(ctx)
    local state = ctx.state.get()
    if type(state) ~= "table" then
        ctx.fail("Повреждённое состояние игры: ожидается JSON-объект")
    end
    if ctx.game.is_finished() then
        ctx.timer.cancel("round_end")
        return
    end
    if state.phase == "round" and (tonumber(state.deadline_ms) or 0) > 0 then
        local remaining_ms = state.deadline_ms - ctx.time.now()
        local delay = remaining_ms / 1000
        if delay < 0 then delay = 0 end
        ctx.timer.after(delay, "round_end", { round = state.round })
    end
end

function game.on_action(ctx, action)
    if type(action) ~= "table" then
        ctx.fail("Некорректное действие")
    end
    local state = ctx.state.get()
    local settings = ctx.settings.get()

    if action.type == "round.start" then
        if state.phase == "round" then
            ctx.fail("Раунд уже идёт")
        end
        local total = tonumber(state.rounds_total or settings.rounds) or 1
        local current = tonumber(state.round) or 0
        if current >= total then
            ctx.fail("Все раунды уже проведены")
        end
        local next_round = current + 1
        local payload = action.payload
        if type(payload) == "table" and payload.round ~= nil then
            if tonumber(payload.round) ~= next_round then
                ctx.fail(string.format("Ожидается раунд %d", next_round))
            end
        end
        local duration = tonumber(settings.round_duration) or 60
        local now = ctx.time.now()
        state.phase = "round"
        state.round = next_round
        state.rounds_total = total
        state.deadline_ms = now + duration * 1000
        ctx.timer.cancel("round_end")
        ctx.timer.after(duration, "round_end", { round = next_round })
        ctx.state.set(state)
        ctx.emit("round.started", {
            round = next_round,
            duration_seconds = duration,
            deadline_ms = state.deadline_ms,
        }, "public")
        return
    end

    if action.type == "round.finish" then
        if state.phase ~= "round" then
            ctx.fail("Сейчас нет активного раунда")
        end
        rounds.finish_round(ctx, state, settings, "manual")
        return
    end

    ctx.fail("Неизвестное действие: " .. tostring(action.type))
end

function game.on_attempt(ctx, attempt)
    local state = ctx.state.get()
    local settings = ctx.settings.get()
    if state.phase ~= "round" then
        ctx.fail("Попытка не принята: раунд не активен")
    end
    if type(state.scores) ~= "table" then state.scores = {} end
    if type(state.applied) ~= "table" then state.applied = {} end

    local delta = scoring.delta_for(attempt, settings)
    local team_id = attempt.team_id
    local current = tonumber(state.scores[team_id]) or 0
    local total = current + delta
    state.scores[team_id] = total
    state.applied[attempt.id] = {
        team_id = team_id,
        team_number = attempt.team_number,
        delta = delta,
        score = attempt.score,
        outcome = attempt.outcome,
        round = state.round,
        task_id = attempt.task_id,
    }
    ctx.state.set(state)
    ctx.emit("score.updated", {
        team_id = team_id,
        team_number = attempt.team_number,
        score = total,
        delta = delta,
        attempt_id = attempt.id,
        round = state.round,
        task_id = attempt.task_id,
        outcome = attempt.outcome,
        cancelled = false,
    }, "public")
end

function game.on_attempt_cancelled(ctx, attempt)
    local state = ctx.state.get()
    if type(state.applied) ~= "table" then
        return
    end
    local applied = state.applied[attempt.id]
    if applied == nil then
        return
    end
    if type(state.scores) ~= "table" then state.scores = {} end
    local team_id = applied.team_id or attempt.team_id
    local current = tonumber(state.scores[team_id]) or 0
    local delta = tonumber(applied.delta) or 0
    local restored = current - delta
    state.scores[team_id] = restored
    state.applied[attempt.id] = nil
    ctx.state.set(state)
    ctx.emit("score.updated", {
        team_id = team_id,
        team_number = applied.team_number or attempt.team_number,
        score = restored,
        delta = -delta,
        attempt_id = attempt.id,
        round = applied.round or state.round,
        task_id = applied.task_id or attempt.task_id,
        outcome = attempt.outcome,
        cancelled = true,
    }, "public")
end

function game.on_timer(ctx, timer_id, data)
    if timer_id ~= "round_end" then
        return
    end
    local state = ctx.state.get()
    local settings = ctx.settings.get()
    if state.phase ~= "round" then
        return
    end
    if type(data) == "table" and data.round ~= nil then
        if tonumber(data.round) ~= tonumber(state.round) then
            return
        end
    end
    rounds.finish_round(ctx, state, settings, "timer")
end

function game.on_core_event(ctx, event)
    if type(event) ~= "table" then
        return
    end
    local state = ctx.state.get()
    local event_type = event.type
    if event_type == "teams.count_changed" then
        local data = event.data or {}
        ctx.log("info", "Teams count changed: " .. tostring(data.count))
    elseif event_type == "task.created" then
        local data = event.data or {}
        ctx.log("info", "Task created: " .. tostring(data.title))
    elseif event_type == "task.deleted" then
        local data = event.data or {}
        ctx.log("info", "Task deleted: " .. tostring(data.task_id))
    elseif event_type == "group.created" then
        local data = event.data or {}
        ctx.log("info", "Group created: " .. tostring(data.name))
    elseif event_type == "group.deleted" then
        local data = event.data or {}
        ctx.log("info", "Group deleted: " .. tostring(data.group_id))
    elseif event_type == "game.finished" then
        if state.phase == "round" then
            state.phase = "finished"
            state.deadline_ms = 0
            ctx.timer.cancel("round_end")
            ctx.state.set(state)
        end
        ctx.log("info", "Game finished")
    end
end

function game.on_settings_change(ctx, proposed)
    local state = ctx.state.get()
    if state.phase == "round" then
        ctx.fail("Нельзя менять настройки во время раунда")
    end
    local current_round = tonumber(state.round) or 0
    local normalized, err = rounds.validate_settings(proposed, current_round)
    if not normalized then
        ctx.fail(err or "Некорректные настройки игры")
    end
    state.rounds_total = normalized.rounds
    ctx.settings.set(normalized)
    ctx.state.set(state)
end

function game.get_class_view(ctx)
    local state = ctx.state.get()
    local settings = ctx.settings.get()
    return {
        phase = state.phase or "idle",
        round = tonumber(state.round) or 0,
        rounds_total = tonumber(state.rounds_total or settings.rounds) or 1,
        deadline_ms = tonumber(state.deadline_ms) or 0,
        now_ms = ctx.time.now(),
        round_duration = tonumber(settings.round_duration) or 60,
        scores = score_rows(ctx, state, false),
    }
end

function game.get_presenter_view(ctx)
    local state = ctx.state.get()
    local settings = ctx.settings.get()
    local round = tonumber(state.round) or 0
    local total = tonumber(state.rounds_total or settings.rounds) or 1
    local applied_count = 0
    if type(state.applied) == "table" then
        for _ in pairs(state.applied) do
            applied_count = applied_count + 1
        end
    end
    return {
        phase = state.phase or "idle",
        round = round,
        rounds_total = total,
        can_start = state.phase ~= "round" and round < total,
        next_round = round + 1,
        deadline_ms = tonumber(state.deadline_ms) or 0,
        now_ms = ctx.time.now(),
        round_duration = tonumber(settings.round_duration) or 60,
        penalty = tonumber(settings.penalty) or 0,
        applied_count = applied_count,
        scores = score_rows(ctx, state, true),
        actions = {
            {
                type = "round.start",
                title = "Начать раунд",
                enabled = state.phase ~= "round" and round < total,
            },
            {
                type = "round.finish",
                title = "Завершить раунд",
                enabled = state.phase == "round",
            },
        },
    }
end

return game
