-- Settings schema, defaults and validation for the Regatta game type.
local M = {}

M.SCHEMA_VERSION = 1
M.DEFAULT_ROUND_COUNT = 4
M.DEFAULT_DURATIONS = { 600, 900, 1200, 900 }
M.DEFAULT_MAX_SCORE = 10
M.MAX_ROUNDS = 12
M.MAX_DURATION_SECONDS = 86400
M.MAX_SCORE_LIMIT = 1000000

M.TYPE_KEYS = { "a", "g", "l" }
M.TYPE_LABELS = { "А", "Г", "Л" }

local function as_number(v)
    if type(v) ~= "number" then
        return nil
    end
    if v ~= v or v == math.huge or v == -math.huge then
        return nil
    end
    return v
end

local function is_integer(v)
    return type(v) == "number" and v == math.floor(v) and v == v and v ~= math.huge and v ~= -math.huge
end

function M.label(slot, round_number)
    return M.TYPE_LABELS[slot] .. tostring(round_number)
end

function M.default_settings()
    local rounds = {}
    for i = 1, M.DEFAULT_ROUND_COUNT do
        rounds[i] = {
            number = i,
            duration_seconds = M.DEFAULT_DURATIONS[i],
            max_scores = { a = M.DEFAULT_MAX_SCORE, g = M.DEFAULT_MAX_SCORE, l = M.DEFAULT_MAX_SCORE },
        }
    end
    return {
        schema_version = M.SCHEMA_VERSION,
        round_count = M.DEFAULT_ROUND_COUNT,
        rounds = rounds,
    }
end

-- Validates and normalizes settings. Empty/missing settings fall back to the
-- documented defaults; any partially specified invalid object is rejected.
function M.validate(input)
    if input == nil then
        return M.default_settings(), nil
    end
    if type(input) ~= "table" then
        return nil, "Настройки должны быть JSON-объектом"
    end
    if next(input) == nil then
        return M.default_settings(), nil
    end

    local version = input.schema_version
    if version ~= nil and (type(version) ~= "number" or version ~= M.SCHEMA_VERSION) then
        return nil, "Неподдерживаемая версия настроек"
    end

    local round_count = input.round_count
    if round_count == nil and type(input.rounds) == "table" then
        round_count = #input.rounds
    end
    round_count = as_number(round_count)
    if not is_integer(round_count) or round_count < 1 or round_count > M.MAX_ROUNDS then
        return nil, string.format("Количество раундов должно быть целым числом от 1 до %d", M.MAX_ROUNDS)
    end

    if type(input.rounds) ~= "table" or #input.rounds ~= round_count then
        return nil, "Количество элементов rounds должно совпадать с round_count"
    end

    local rounds = {}
    for i = 1, round_count do
        local raw = input.rounds[i]
        if type(raw) ~= "table" then
            return nil, string.format("Раунд %d должен быть объектом", i)
        end

        local duration = raw.duration_seconds
        if duration == nil and raw.duration_minutes ~= nil then
            local mins = as_number(raw.duration_minutes)
            if is_integer(mins) then
                duration = mins * 60
            end
        end
        duration = as_number(duration)
        if not is_integer(duration) or duration < 1 or duration > M.MAX_DURATION_SECONDS then
            return nil, string.format("Длительность раунда %d должна быть целым числом секунд от 1 до %d", i, M.MAX_DURATION_SECONDS)
        end

        local max_scores = raw.max_scores
        if max_scores == nil then
            max_scores = {}
        end
        if type(max_scores) ~= "table" then
            return nil, string.format("Максимальные баллы раунда %d должны быть объектом", i)
        end
        local normalized_scores = {}
        for _, key in ipairs(M.TYPE_KEYS) do
            local value = max_scores[key]
            if value == nil then
                value = M.DEFAULT_MAX_SCORE
            end
            value = as_number(value)
            if not is_integer(value) or value < 0 or value > M.MAX_SCORE_LIMIT then
                return nil, string.format("Максимальный балл задачи %s%d должен быть целым числом от 0 до %d", M.TYPE_LABELS[key == "a" and 1 or (key == "g" and 2 or 3)], i, M.MAX_SCORE_LIMIT)
            end
            normalized_scores[key] = value
        end

        rounds[i] = {
            number = i,
            duration_seconds = duration,
            max_scores = normalized_scores,
        }
    end

    return {
        schema_version = M.SCHEMA_VERSION,
        round_count = round_count,
        rounds = rounds,
    }, nil
end

-- Loads already-normalized stored settings without silently inventing values.
function M.load_stored(raw)
    local normalized, err = M.validate(raw)
    if not normalized then
        return nil, err
    end
    return normalized, nil
end

return M
