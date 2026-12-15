BEGIN;

CREATE TABLE IF NOT EXISTS issues (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    text text NOT NULL CHECK (text ~ '[^[:space:]]'),
    status text NOT NULL DEFAULT 'open'
        CHECK (status IN ('open', 'worked_on', 'ready_for_review', 'complete')),
    created_at timestamptz NOT NULL DEFAULT now()
);

-- Upgrade the original title/description schema on the first run.
DO $$
BEGIN
    IF EXISTS (SELECT FROM pg_attribute
               WHERE attrelid = 'issues'::regclass AND attname = 'title' AND NOT attisdropped) THEN
        ALTER TABLE issues RENAME COLUMN title TO text;
        ALTER TABLE issues DROP CONSTRAINT issues_status_check;
        UPDATE issues SET
            text = concat_ws(E'\n\n', text, nullif(description, '')),
            status = CASE status WHEN 'in_progress' THEN 'worked_on'
                                 WHEN 'closed' THEN 'complete' ELSE status END;
        ALTER TABLE issues DROP COLUMN description,
            ADD CONSTRAINT issues_status_check
                CHECK (status IN ('open', 'worked_on', 'ready_for_review', 'complete'));
    END IF;
END;
$$;

-- Usernames are permanent. Revoking access clears only the token hash.
CREATE TABLE IF NOT EXISTS users (
    name text PRIMARY KEY CHECK (name ~ '[^[:space:]]' AND length(name) <= 100),
    token_hash bytea UNIQUE CHECK (octet_length(token_hash) = 32)
);

-- Issues created before individual tokens have no known creator.
ALTER TABLE issues
    ADD COLUMN IF NOT EXISTS created_by text REFERENCES users (name),
    ADD COLUMN IF NOT EXISTS assignee text REFERENCES users (name);

CREATE TABLE IF NOT EXISTS sprints (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    started_at timestamptz NOT NULL DEFAULT now(),
    ended_at timestamptz
);

CREATE UNIQUE INDEX IF NOT EXISTS one_active_sprint ON sprints ((true)) WHERE ended_at IS NULL;

CREATE TABLE IF NOT EXISTS sprint_issues (
    sprint_id bigint NOT NULL REFERENCES sprints (id),
    issue_id bigint NOT NULL REFERENCES issues (id),
    PRIMARY KEY (sprint_id, issue_id)
);

COMMIT;
