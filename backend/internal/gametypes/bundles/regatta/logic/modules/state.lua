-- Compact, versioned plugin_state validation/creation for Regatta.
local M = {}

M.SCHEMA_VERSION = 1
M.STATUSES = {
    waiting = true,
    running = true,
    paused = true,
    checking = true,
    published = true,
}

local function is_int(v)
    return type(v) == "number" and v == math.floor(v) and v == v and v ~= math.huge and v ~= -math.huge
end

local function is_number(v)
    return type(v) == "number" and v == v and v ~= math.huge and v ~= -math.huge
end

function M.new(settings)
    local rounds = {}
    for i = 1, settings.round_count do
        rounds[i] = {
            number = i,
            duration_seconds = settings.rounds[i].duration_seconds,
            status = "waiting",
            deadline_ms = 0,
            remaining_ms = 0,
            added_seconds = 0,
            timer_revision = 0,
            published = false,
            published_at_ms = 0,
        }
    end
    return {
        schema_version = M.SCHEMA_VERSION,
        phase = "waiting",
        current_round = 0,
        published_rounds = {},
        rounds = rounds,
        scores_revision = 0,
    }
end

-- Validates persisted state and returns a clear error for corrupted versions.
function M.validate(state)
    if type(state) ~= "table" then
        return false, "Повреждённое состояние игры: ожидается JSON-объект"
    end
    if not is_int(state.schema_version) or state.schema_version ~= M.SCHEMA_VERSION then
        return false, string.format("Неподдерживаемая версия состояния игры (ожидается %d)", M.SCHEMA_VERSION)
    end
    if state.phase ~= "waiting" and state.phase ~= "playing" and state.phase ~= "finished" then
        return false, "Повреждённое состояние игры: неизвестная фаза"
    end
    if type(state.rounds) ~= "table" or #state.rounds < 1 then
        return false, "Повреждённое состояние игры: отсутствуют раунды"
    end
    if not is_int(state.current_round) then
        return false, "Повреждённое состояние игры: некорректный текущий раунд"
    end
    local current = state.current_round
    if current < 0 or current > #state.rounds then
        return false, "Повреждённое состояние игры: текущий раунд вне диапазона"
    end
    for i = 1, #state.rounds do
        local r = state.rounds[i]
        if type(r) ~= "table" then
            return false, string.format("Повреждённое состояние игры: раунд %d отсутствует", i)
        end
        if r.number ~= i then
            return false, string.format("Повреждённое состояние игры: некорректный номер раунда %d", i)
        end
        if not M.STATUSES[r.status] then
            return false, string.format("Повреждённое состояние игры: неизвестный статус раунда %d", i)
        end
        if not is_number(r.duration_seconds) or r.duration_seconds <= 0 then
            return false, string.format("Повреждённое состояние игры: некорректная длительность раунда %d", i)
        end
        if not is_number(r.deadline_ms) or not is_number(r.remaining_ms) or not is_number(r.added_seconds) then
            return false, string.format("Повреждённое состояние игры: некорректные таймеры раунда %d", i)
        end
        if not is_int(r.timer_revision) then
            return false, string.format("Повреждённое состояние игры: некорректная ревизия таймера раунда %d", i)
        end
        if type(r.published) ~= "boolean" then
            return false, string.format("Повреждённое состояние игры: некорректный признак публикации раунда %d", i)
        end
        if r.published ~= (r.status == "published") then
            return false, string.format("Повреждённое состояние игры: статус и публикация раунда %d не согласованы", i)
        end
    end
    if not is_int(state.scores_revision) then
        return false, "Повреждённое состояние игры: некорректная ревизия баллов"
    end
    if type(state.published_rounds) ~= "table" then
        return false, "Повреждённое состояние игры: отсутствует список опубликованных раундов"
    end
    local published_count = 0
    for i = 1, #state.rounds do
        if state.rounds[i].published then
            published_count = published_count + 1
            if state.published_rounds[published_count] ~= i then
                return false, "Повреждённое состояние игры: список опубликованных раундов не согласован"
            end
        end
    end
    if #state.published_rounds ~= published_count then
        return false, "Повреждённое состояние игры: список опубликованных раундов не согласован"
    end
    return true, nil
end

function M.current(state)
    local n = tonumber(state.current_round) or 0
    if n >= 1 and n <= #state.rounds then
        return state.rounds[n]
    end
    return nil
end

function M.find(state, number)
    local n = tonumber(number)
    if n and n >= 1 and n <= #state.rounds and n == math.floor(n) then
        return state.rounds[n]
    end
    return nil
end

return M
