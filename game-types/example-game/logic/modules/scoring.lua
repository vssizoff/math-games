-- Scoring rules for the example game.
-- Failed attempts subtract `penalty` points (0 if no penalty is configured);
-- scored attempts add the absolute score reported by the presenter.

local M = {}

function M.delta_for(attempt, settings)
    if attempt.outcome == "failed" then
        local penalty = tonumber(settings.penalty) or 0
        return -penalty
    end
    return tonumber(attempt.score) or 0
end

return M
