-- Settings validation and round transition helpers.

local M = {}

local DEFAULTS = {
    rounds = 3,
    round_duration = 60,
    penalty = 5,
}

local function check_number(raw, name, min, max, default)
    local value = raw[name]
    if value == nil then
        return default
    end
    if type(value) ~= "number" then
        return nil, "Поле " .. name .. " должно быть числом"
    end
    if value ~= value then
        return nil, "Поле " .. name .. " должно быть числом"
    end
    if value < min or value > max then
        return nil, string.format("Поле %s должно быть в диапазоне от %g до %g", name, min, max)
    end
    return value
end

-- validate_settings checks proposed settings and returns a normalized table or nil, error.
function M.validate_settings(raw, current_round)
    if type(raw) ~= "table" then
        return nil, "Настройки должны быть JSON-объектом"
    end
    local rounds, err = check_number(raw, "rounds", 1, 10, DEFAULTS.rounds)
    if not rounds then return nil, err end
    if math.floor(rounds) ~= rounds then
        return nil, "Количество раундов должно быть целым числом"
    end
    if rounds < current_round then
        return nil, "Нельзя уменьшить число раундов ниже уже начатых"
    end
    local duration
    duration, err = check_number(raw, "round_duration", 1, 3600, DEFAULTS.round_duration)
    if not duration then return nil, err end
    local penalty
    penalty, err = check_number(raw, "penalty", 0, 1000, DEFAULTS.penalty)
    if not penalty then return nil, err end
    return {
        rounds = math.floor(rounds),
        round_duration = duration,
        penalty = penalty,
    }
end

-- finish_round ends the active round, emits a public event and finishes the game
-- after the last round.
function M.finish_round(ctx, state, settings, reason)
    local finished_round = tonumber(state.round) or 0
    local total = tonumber(state.rounds_total or settings.rounds) or 1
    local last = finished_round >= total
    state.phase = "idle"
    state.deadline_ms = 0
    ctx.timer.cancel("round_end")
    ctx.emit("round.finished", {
        round = finished_round,
        reason = reason,
        last = last,
        round_duration = tonumber(settings.round_duration) or 60,
    }, "public")
    if last then
        state.phase = "finished"
        ctx.state.set(state)
        ctx.game.finish()
    else
        ctx.state.set(state)
    end
end

return M
