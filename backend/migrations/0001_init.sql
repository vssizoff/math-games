-- Initial schema for the math games platform.

CREATE TABLE users (
    id            uuid PRIMARY KEY,
    oidc_issuer   text NOT NULL,
    oidc_subject  text NOT NULL,
    username      text NOT NULL DEFAULT '',
    display_name  text NOT NULL DEFAULT '',
    email         text NOT NULL DEFAULT '',
    groups        jsonb NOT NULL DEFAULT '[]'::jsonb,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (oidc_issuer, oidc_subject)
);

CREATE TABLE sessions (
    id          text PRIMARY KEY,
    user_id     uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at  timestamptz NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sessions_user_idx ON sessions(user_id);
CREATE INDEX sessions_expires_idx ON sessions(expires_at);

CREATE TABLE oidc_auth_states (
    state          text PRIMARY KEY,
    nonce          text NOT NULL,
    code_verifier  text NOT NULL,
    redirect_to    text NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE game_types (
    type_id        text PRIMARY KEY,
    scoring_mode   text NOT NULL CHECK (scoring_mode IN ('universal', 'custom')),
    active         boolean NOT NULL DEFAULT false,
    version        text NOT NULL DEFAULT '',
    registered_by  uuid REFERENCES users(id),
    registered_at  timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE games (
    id              uuid PRIMARY KEY,
    name            text NOT NULL,
    type_id         text NOT NULL REFERENCES game_types(type_id),
    logic_version   text NOT NULL,
    created_by      uuid NOT NULL REFERENCES users(id),
    finished        boolean NOT NULL DEFAULT false,
    finished_at     timestamptz,
    settings        jsonb NOT NULL DEFAULT '{}'::jsonb,
    plugin_state    jsonb NOT NULL DEFAULT '{}'::jsonb,
    state_revision  bigint NOT NULL DEFAULT 0,
    runtime_error   text,
    runtime_error_at timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX games_finished_created_idx ON games(finished, created_at DESC);

CREATE TABLE game_presenters (
    game_id     uuid NOT NULL REFERENCES games(id) ON DELETE CASCADE,
    user_id     uuid NOT NULL REFERENCES users(id),
    role        text NOT NULL CHECK (role IN ('creator', 'presenter')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (game_id, user_id)
);
CREATE UNIQUE INDEX game_presenters_one_creator_idx ON game_presenters(game_id) WHERE role = 'creator';

CREATE TABLE presenter_join_requests (
    id          uuid PRIMARY KEY,
    game_id     uuid NOT NULL REFERENCES games(id) ON DELETE CASCADE,
    user_id     uuid NOT NULL REFERENCES users(id),
    status      text NOT NULL CHECK (status IN ('pending', 'approved', 'rejected')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    decided_by  uuid REFERENCES users(id),
    decided_at  timestamptz
);
CREATE UNIQUE INDEX presenter_join_requests_pending_idx ON presenter_join_requests(game_id, user_id) WHERE status = 'pending';
CREATE INDEX presenter_join_requests_game_idx ON presenter_join_requests(game_id, created_at DESC);

CREATE TABLE teams (
    id          uuid PRIMARY KEY,
    game_id     uuid NOT NULL REFERENCES games(id) ON DELETE CASCADE,
    number      int NOT NULL CHECK (number >= 1),
    active      boolean NOT NULL DEFAULT true,
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (game_id, number)
);

CREATE TABLE task_groups (
    id          uuid PRIMARY KEY,
    game_id     uuid NOT NULL REFERENCES games(id) ON DELETE CASCADE,
    name        text NOT NULL,
    is_default  boolean NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX task_groups_one_default_idx ON task_groups(game_id) WHERE is_default;

CREATE TABLE tasks (
    id          uuid PRIMARY KEY,
    game_id     uuid NOT NULL REFERENCES games(id) ON DELETE CASCADE,
    group_id    uuid NOT NULL REFERENCES task_groups(id),
    title       text NOT NULL,
    position    int NOT NULL DEFAULT 0,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    deleted_at  timestamptz
);
CREATE INDEX tasks_game_group_idx ON tasks(game_id, group_id) WHERE deleted_at IS NULL;

CREATE TABLE materials (
    id           uuid PRIMARY KEY,
    game_id      uuid NOT NULL REFERENCES games(id) ON DELETE CASCADE,
    target_type  text NOT NULL CHECK (target_type IN ('game', 'group', 'task')),
    target_id    uuid,
    body         text NOT NULL DEFAULT '',
    created_by   uuid NOT NULL REFERENCES users(id),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CHECK ((target_type = 'game' AND target_id IS NULL) OR (target_type <> 'game' AND target_id IS NOT NULL))
);
CREATE INDEX materials_game_target_idx ON materials(game_id, target_type, target_id);

CREATE TABLE files (
    id             uuid PRIMARY KEY,
    game_id        uuid NOT NULL REFERENCES games(id) ON DELETE CASCADE,
    material_id    uuid NOT NULL REFERENCES materials(id) ON DELETE CASCADE,
    storage_key    text NOT NULL UNIQUE,
    original_name  text NOT NULL,
    content_type   text NOT NULL,
    size_bytes     bigint NOT NULL CHECK (size_bytes >= 0),
    created_by     uuid NOT NULL REFERENCES users(id),
    created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX files_material_idx ON files(material_id);

CREATE TABLE attempts (
    id                uuid PRIMARY KEY,
    game_id           uuid NOT NULL REFERENCES games(id) ON DELETE CASCADE,
    team_id           uuid NOT NULL REFERENCES teams(id),
    task_id           uuid NOT NULL REFERENCES tasks(id),
    presenter_id      uuid NOT NULL REFERENCES users(id),
    score             double precision NOT NULL,
    outcome           text NOT NULL CHECK (outcome IN ('scored', 'failed')),
    payload           jsonb NOT NULL DEFAULT '{}'::jsonb,
    action_id         text NOT NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    cancelled_at      timestamptz,
    cancelled_by      uuid REFERENCES users(id),
    cancel_reason     text NOT NULL DEFAULT '',
    cancel_action_id  text,
    UNIQUE (game_id, action_id)
);
CREATE UNIQUE INDEX attempts_cancel_action_idx ON attempts(game_id, cancel_action_id) WHERE cancel_action_id IS NOT NULL;
CREATE INDEX attempts_game_created_idx ON attempts(game_id, created_at DESC);

CREATE TABLE game_events (
    id             bigserial PRIMARY KEY,
    game_id        uuid NOT NULL REFERENCES games(id) ON DELETE CASCADE,
    seq            bigint NOT NULL,
    revision       bigint NOT NULL,
    kind           text NOT NULL CHECK (kind IN ('lua', 'core', 'audit', 'system')),
    type           text NOT NULL,
    audience       text NOT NULL CHECK (audience IN ('public', 'presenters', 'internal')),
    data           jsonb NOT NULL DEFAULT '{}'::jsonb,
    actor_user_id  uuid REFERENCES users(id),
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (game_id, seq)
);
CREATE INDEX game_events_game_id_idx ON game_events(game_id, id DESC);

CREATE TABLE event_outbox (
    id            bigserial PRIMARY KEY,
    event_id      bigint NOT NULL REFERENCES game_events(id) ON DELETE CASCADE,
    created_at    timestamptz NOT NULL DEFAULT now(),
    published_at  timestamptz
);
CREATE INDEX event_outbox_pending_idx ON event_outbox(published_at) WHERE published_at IS NULL;

CREATE TABLE game_state_audit (
    id              bigserial PRIMARY KEY,
    game_id         uuid NOT NULL REFERENCES games(id) ON DELETE CASCADE,
    author_user_id  uuid NOT NULL REFERENCES users(id),
    old_state       jsonb,
    new_state       jsonb NOT NULL,
    reason          text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX game_state_audit_game_idx ON game_state_audit(game_id, id DESC);

CREATE TABLE idempotency_keys (
    scope            text NOT NULL,
    endpoint         text NOT NULL,
    key              text NOT NULL,
    response_status  int NOT NULL,
    response_body    jsonb NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (scope, endpoint, key)
);
