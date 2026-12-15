-- Exercise upgrades on temporary tables without touching real rows or sequences.
SET search_path = pg_temp;
CREATE TEMP TABLE issues (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    title text NOT NULL CHECK (title ~ '[^[:space:]]'),
    description text NOT NULL DEFAULT '',
    status text NOT NULL DEFAULT 'open' CHECK (status IN ('open','in_progress','closed')),
    created_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO issues (title, description, status) VALUES
    ('First', 'Details', 'in_progress'), ('Second', '', 'closed');
\ir schema.sql
\ir schema.sql

BEGIN;

DO $$
DECLARE
    issue issues%ROWTYPE;
    sprint bigint;
BEGIN
    IF NOT EXISTS (SELECT FROM issues WHERE id = 1 AND text = E'First\n\nDetails' AND status = 'worked_on')
       OR NOT EXISTS (SELECT FROM issues WHERE id = 2 AND text = 'Second' AND status = 'complete') THEN
        RAISE EXCEPTION 'Legacy issues were not preserved';
    END IF;

    INSERT INTO issues (text) VALUES ('Test issue') RETURNING * INTO issue;
    IF issue.status <> 'open' THEN
        RAISE EXCEPTION 'New issues should be open';
    END IF;

    UPDATE issues SET status = 'worked_on' WHERE id = issue.id;
    UPDATE issues SET status = 'ready_for_review' WHERE id = issue.id;
    UPDATE issues SET status = 'complete' WHERE id = issue.id;

    BEGIN
        UPDATE issues SET status = 'unknown' WHERE id = issue.id;
        RAISE EXCEPTION 'Invalid status accepted';
    EXCEPTION WHEN check_violation THEN
        NULL;
    END;

    BEGIN
        INSERT INTO issues (text) VALUES (E' \n\t');
        RAISE EXCEPTION 'Blank text accepted';
    EXCEPTION WHEN check_violation THEN
        NULL;
    END;

    INSERT INTO sprints DEFAULT VALUES RETURNING id INTO sprint;
    BEGIN
        INSERT INTO sprints DEFAULT VALUES;
        RAISE EXCEPTION 'Second active sprint accepted';
    EXCEPTION WHEN unique_violation THEN
        NULL;
    END;

    INSERT INTO sprint_issues VALUES (sprint, issue.id);
    UPDATE sprints SET ended_at = now() WHERE id = sprint;
    INSERT INTO sprints DEFAULT VALUES;
    IF NOT EXISTS (SELECT FROM sprint_issues WHERE sprint_id = sprint AND issue_id = issue.id) THEN
        RAISE EXCEPTION 'Sprint history lost';
    END IF;
END;
$$;

ROLLBACK;
