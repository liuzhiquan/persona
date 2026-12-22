CREATE TABLE recording_owner_actions (
    token_hash       TEXT PRIMARY KEY,
    recording_id     TEXT NOT NULL,
    purpose          TEXT NOT NULL,
    machine_id       TEXT NOT NULL DEFAULT '',
    session_id       TEXT NOT NULL DEFAULT '',
    approver_device  TEXT NOT NULL,
    extension_key    TEXT NOT NULL,
    generation       TEXT NOT NULL,
    expires_at       TIMESTAMPTZ NOT NULL,
    consumed_at      TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX recording_owner_actions_expires ON recording_owner_actions (expires_at);
