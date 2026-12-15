package server

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/lib/pq"
)

var noSprint = problem{409, "no_active_sprint", "Start a sprint first."}

type sprint struct {
	ID        int64      `json:"id"`
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at"`
}

func readSprint(row *sql.Row, missing problem) (sprint, error) {
	var s sprint
	err := row.Scan(&s.ID, &s.StartedAt, &s.EndedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return s, missing
	}
	return s, err
}

func (a api) startSprint(r *http.Request) (any, error) {
	return readSprint(a.db.QueryRowContext(r.Context(), `
        INSERT INTO sprints DEFAULT VALUES ON CONFLICT DO NOTHING
        RETURNING id, started_at, ended_at`), problem{409, "sprint_active", "End the active sprint first."})
}

func (a api) currentSprint(r *http.Request) (any, error) {
	return readSprint(a.db.QueryRowContext(r.Context(),
		"SELECT id, started_at, ended_at FROM sprints WHERE ended_at IS NULL"), noSprint)
}

// Keep the CLI's unqualified commands while allowing the board to pin a
// mutation to the sprint the user saw, even when it ends concurrently.
func expectedSprint(r *http.Request) (*int64, problem, error) {
	q := r.URL.Query()
	if !q.Has("sprint_id") {
		return nil, noSprint, nil
	}
	id, err := parseID(q.Get("sprint_id"))
	return &id, problem{409, "sprint_changed", "Sprint is no longer active. Refresh the sprint list."}, err
}

func (a api) endSprint(r *http.Request) (any, error) {
	expected, missing, err := expectedSprint(r)
	if err != nil {
		return nil, err
	}
	return readSprint(a.db.QueryRowContext(r.Context(), `
        UPDATE sprints SET ended_at=now() WHERE ended_at IS NULL
        AND ($1::bigint IS NULL OR id=$1)
        RETURNING id, started_at, ended_at`, expected), missing)
}

func (a api) listSprints(r *http.Request) (any, error) {
	rows, err := a.db.QueryContext(r.Context(), "SELECT id, started_at, ended_at FROM sprints ORDER BY id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sprints := []sprint{}
	for rows.Next() {
		var s sprint
		if err := rows.Scan(&s.ID, &s.StartedAt, &s.EndedAt); err != nil {
			return nil, err
		}
		sprints = append(sprints, s)
	}
	return sprints, rows.Err()
}

func (a api) addIssues(r *http.Request) (any, error) {
	var input struct {
		IDs []int64 `json:"issue_ids"`
	}
	if err := decode(r, &input); err != nil {
		return nil, err
	}
	if len(input.IDs) == 0 {
		return nil, invalid("Supply one or more issue IDs.")
	}
	for _, id := range input.IDs {
		if id < 1 {
			return nil, invalid("Expected positive issue IDs.")
		}
	}
	// Lock the active row against concurrent sprint end. The whole batch succeeds or fails together.
	expected, missing, err := expectedSprint(r)
	if err != nil {
		return nil, err
	}
	var sprintID int64
	err = a.db.QueryRowContext(r.Context(), `
        WITH active AS (
            SELECT id FROM sprints WHERE ended_at IS NULL AND ($2::bigint IS NULL OR id=$2) FOR UPDATE
        ), added AS (
            INSERT INTO sprint_issues (sprint_id,issue_id)
            SELECT id, unnest($1::bigint[]) FROM active
            ON CONFLICT DO NOTHING
        )
        SELECT id FROM active`, pq.Array(input.IDs), expected).Scan(&sprintID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, missing
	}
	var pgErr *pq.Error
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return nil, problem{404, "issue_not_found", "One or more issues do not exist."}
	}
	return map[string]any{"sprint_id": sprintID, "issue_ids": input.IDs}, err
}
