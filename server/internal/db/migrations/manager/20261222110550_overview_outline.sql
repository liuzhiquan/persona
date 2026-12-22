-- The Overview's direction question outline (#38708): one tree of groups, subgroups, questions and task references per
-- direction ('' is the main conversation), plus the owner-editable summarization prompt. Both are new side tables; no
-- existing table changes, so older binaries keep working and simply never read them.
CREATE TABLE overview_outline_nodes (
    id text PRIMARY KEY CHECK (length(btrim(id)) > 0),
    direction_id text NOT NULL DEFAULT '',
    parent_id text NULL REFERENCES overview_outline_nodes(id) ON DELETE CASCADE,
    sort_order bigint NOT NULL DEFAULT 0,
    activity_date date NOT NULL,
    kind text NOT NULL CHECK (kind IN ('group', 'subgroup', 'question', 'task_ref')),
    source_kind text NOT NULL DEFAULT 'chat' CHECK (source_kind IN ('task', 'chat')),
    title text NOT NULL CHECK (length(btrim(title)) > 0 AND length(title) <= 300),
    summary text NOT NULL DEFAULT '' CHECK (length(summary) <= 2000),
    status text NOT NULL DEFAULT 'in_progress'
        CHECK (status IN ('concluded', 'in_progress', 'blocked', 'interrupted')),
    source_conversation_id text NULL,
    source_message_anchor text NULL,
    source_todo_id text NULL,
    -- source_key is the extractor's stable identity for an automatic node (unique per direction); manual nodes have none.
    source_key text NULL,
    -- revision rises on every substantive conclusion change; a node is read while acked_revision >= revision.
    revision bigint NOT NULL DEFAULT 1 CHECK (revision >= 1),
    acked_at timestamptz NULL,
    acked_revision bigint NULL,
    cleared_at timestamptz NULL,
    user_added boolean NOT NULL DEFAULT false,
    user_locked boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CHECK (parent_id IS NULL OR parent_id <> id),
    CHECK ((acked_at IS NULL) = (acked_revision IS NULL))
);

CREATE INDEX overview_outline_nodes_direction_day ON overview_outline_nodes (direction_id, activity_date DESC);
CREATE INDEX overview_outline_nodes_parent ON overview_outline_nodes (parent_id) WHERE parent_id IS NOT NULL;
CREATE UNIQUE INDEX overview_outline_nodes_source_key ON overview_outline_nodes (direction_id, source_key)
    WHERE source_key IS NOT NULL;

-- scope is 'global' or a direction id; a missing direction row falls back to the global row, then to the built-in default.
CREATE TABLE overview_outline_prompt_config (
    scope text PRIMARY KEY CHECK (length(btrim(scope)) > 0),
    custom_instructions text NOT NULL DEFAULT '' CHECK (length(custom_instructions) <= 8000),
    require_explicit_subject boolean NOT NULL DEFAULT true,
    updated_at timestamptz NOT NULL
);

-- Reverse-order rollback for operators (the migration framework applies forward files only):
-- DROP TABLE overview_outline_prompt_config;
-- DROP TABLE overview_outline_nodes;
