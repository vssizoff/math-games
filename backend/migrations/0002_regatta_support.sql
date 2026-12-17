-- Additive core support required by game types such as regatta:
-- immutable task maximum scores and stable creation ordering for attempts.
ALTER TABLE tasks ADD COLUMN max_score integer NOT NULL DEFAULT 0 CHECK (max_score >= 0);
ALTER TABLE attempts ADD COLUMN seq bigserial;
