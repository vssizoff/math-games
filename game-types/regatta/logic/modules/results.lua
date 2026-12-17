-- Derives public results from core attempts. No scores or attempts are stored in plugin_state.
local settings_mod = require("modules.settings")
local M = {}

local function map_task(task, round_count)
    local pos = tonumber(task.position)
    if pos == nil or pos < 0 or pos >= round_count * 3 then
        return nil
    end
    local round_number = math.floor(pos / 3) + 1
    local slot = (pos % 3) + 1
    return {
        id = task.id,
        title = task.title,
        label = settings_mod.label(slot, round_number),
        code = settings_mod.TYPE_LABELS[slot],
        round = round_number,
        slot = slot,
        max_score = tonumber(task.max_score) or 0,
    }
end

function M.collect_tasks(ctx, round_count)
    local by_id = {}
    local list = {}
    for _, task in ipairs(ctx.tasks.list()) do
        local meta = map_task(task, round_count)
        if meta then
            by_id[meta.id] = meta
            list[#list + 1] = meta
        end
    end
    table.sort(list, function(a, b)
        if a.round == b.round then
            return a.slot < b.slot
        end
        return a.round < b.round
    end)
    return list, by_id
end

function M.map_task(task, round_count)
    return map_task(task, round_count)
end

function M.build(ctx, state)
    local round_count = #state.rounds
    local tasks, by_id = M.collect_tasks(ctx, round_count)

    local teams = {}
    for _, team in ipairs(ctx.teams.list()) do
        if team.active then
            teams[#teams + 1] = { id = team.id, number = tonumber(team.number) or 0, active = true }
        end
    end

    -- Last non-cancelled scored attempt per (published task, team) wins.
    local last = {}
    local attempted = {}
    for _, attempt in ipairs(ctx.attempts.list()) do
        local meta = by_id[attempt.task_id]
        if meta and attempt.outcome == "scored" then
            local round = state.rounds[meta.round]
            if round and round.published then
                if not last[attempt.task_id] then
                    last[attempt.task_id] = {}
                    attempted[attempt.task_id] = {}
                end
                last[attempt.task_id][attempt.team_id] = tonumber(attempt.score) or 0
                attempted[attempt.task_id][attempt.team_id] = true
            end
        end
    end

    local tasks_by_round = {}
    for _, meta in ipairs(tasks) do
        local round = state.rounds[meta.round]
        if round and round.published then
            local results = {}
            local solved = 0
            local full_score = 0
            for _, team in ipairs(teams) do
                local score = 0
                if last[meta.id] and last[meta.id][team.id] ~= nil then
                    score = last[meta.id][team.id]
                end
                results[#results + 1] = {
                    team_id = team.id,
                    team_number = team.number,
                    score = score,
                }
                if score > 0 then
                    solved = solved + 1
                end
                local has_attempt = attempted[meta.id] ~= nil and attempted[meta.id][team.id] == true
                if score == meta.max_score and (meta.max_score > 0 or has_attempt) then
                    full_score = full_score + 1
                end
            end
            if not tasks_by_round[meta.round] then
                tasks_by_round[meta.round] = {}
            end
            table.insert(tasks_by_round[meta.round], {
                id = meta.id,
                title = meta.title,
                label = meta.label,
                code = meta.code,
                round = meta.round,
                slot = meta.slot,
                max_score = meta.max_score,
                results = results,
                solved = solved,
                full_score = full_score,
            })
        end
    end

    -- Published rounds, latest first; unpublished rounds never appear here.
    local published_rounds = {}
    local all_published = round_count > 0
    for number = round_count, 1, -1 do
        local round = state.rounds[number]
        if not round.published then
            all_published = false
        end
        if round.published then
            published_rounds[#published_rounds + 1] = {
                number = number,
                duration_seconds = round.duration_seconds,
                added_seconds = round.added_seconds,
                published_at_ms = round.published_at_ms,
                tasks = tasks_by_round[number] or {},
            }
        end
    end

    local team_rows = {}
    for _, team in ipairs(teams) do
        local total = 0
        local scores = {}
        for _, round in ipairs(published_rounds) do
            for _, task in ipairs(round.tasks) do
                local score = 0
                for _, cell in ipairs(task.results) do
                    if cell.team_id == team.id then
                        score = cell.score
                        break
                    end
                end
                scores[task.id] = score
                total = total + score
            end
        end
        team_rows[#team_rows + 1] = {
            team_id = team.id,
            team_number = team.number,
            active = team.active,
            total = total,
            scores = scores,
        }
    end

    table.sort(team_rows, function(a, b)
        if a.total == b.total then
            return a.team_number < b.team_number
        end
        return a.total > b.total
    end)

    local final_places = {}
    if all_published and #team_rows > 0 then
        local prev_total = nil
        local prev_place = 0
        for i, row in ipairs(team_rows) do
            local place
            if prev_total ~= nil and row.total == prev_total then
                place = prev_place
            else
                place = i
                prev_place = i
            end
            prev_total = row.total
            row.place = place
            final_places[#final_places + 1] = {
                team_id = row.team_id,
                team_number = row.team_number,
                total = row.total,
                place = place,
            }
        end
    end

    return {
        tasks = tasks,
        published_rounds = published_rounds,
        teams = team_rows,
        final_places = final_places,
        all_published = all_published,
    }
end

return M
