package server

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"issue-tracker/internal/users"
)

type issue struct {
	ID        int64   `json:"id"`
	Text      string  `json:"text"`
	Status    string  `json:"status"`
	CreatedBy *string `json:"created_by"`
	Assignee  *string `json:"assignee"`
}

var issueNotFound = problem{404, "issue_not_found", "Issue not found."}

const issueFields = "id, text, status, created_by, assignee"

func validText(text string) bool {
	return strings.TrimSpace(text) != "" && !strings.ContainsRune(text, 0)
}

func validStatus(status string) bool {
	switch status {
	case "open", "worked_on", "ready_for_review", "complete":
		return true
	}
	return false
}

func readIssue(row interface{ Scan(...any) error }) (issue, error) {
	var i issue
	err := row.Scan(&i.ID, &i.Text, &i.Status, &i.CreatedBy, &i.Assignee)
	if errors.Is(err, sql.ErrNoRows) {
		return i, issueNotFound
	}
	return i, err
}

func (a api) createIssue(r *http.Request) (any, error) {
	var input struct {
		Text     string `json:"text"`
		SprintID *int64 `json:"sprint_id"`
	}
	if err := decode(r, &input); err != nil {
		return nil, err
	}
	if !validText(input.Text) {
		return nil, invalid("Issue text must be nonblank and contain no NUL bytes.")
	}
	if input.SprintID != nil {
		// Hold the sprint open through both inserts. A stale board must never
		// create an orphan issue or silently add it to the next sprint.
		i, err := readIssue(a.db.QueryRowContext(r.Context(), `
			WITH active AS (
				SELECT id FROM sprints WHERE id=$1 AND ended_at IS NULL FOR UPDATE
			), created AS (
				INSERT INTO issues (text,created_by) SELECT $2,$3 FROM active
				RETURNING `+issueFields+`
			), added AS (
				INSERT INTO sprint_issues (sprint_id,issue_id)
				SELECT active.id,created.id FROM active CROSS JOIN created
			)
			SELECT * FROM created`, *input.SprintID, input.Text, currentUser(r)))
		if errors.Is(err, issueNotFound) {
			return nil, problem{409, "sprint_changed", "Sprint is no longer active. Refresh the board."}
		}
		return i, err
	}
	return readIssue(a.db.QueryRowContext(r.Context(),
		"INSERT INTO issues (text,created_by) VALUES ($1,$2) RETURNING "+issueFields, input.Text, currentUser(r)))
}

func (a api) getIssue(r *http.Request) (any, error) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return readIssue(a.db.QueryRowContext(r.Context(), "SELECT "+issueFields+" FROM issues WHERE id=$1", id))
}

func (a api) updateIssue(r *http.Request) (any, error) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	var input struct {
		Text   *string `json:"text"`
		Status *string `json:"status"`
	}
	if err := decode(r, &input); err != nil {
		return nil, err
	}
	if input.Text == nil && input.Status == nil {
		return nil, invalid("Supply text or status.")
	}
	if input.Text != nil && !validText(*input.Text) {
		return nil, invalid("Issue text must be nonblank and contain no NUL bytes.")
	}
	if input.Status != nil && !validStatus(*input.Status) {
		return nil, invalid("Expected open, worked_on, ready_for_review or complete.")
	}
	// Claim and update in one statement so concurrent agents cannot both take the same issue.
	row := a.db.QueryRowContext(r.Context(), `
        UPDATE issues SET text=coalesce($2,text), status=coalesce($3,status),
            assignee=CASE $3 WHEN 'worked_on' THEN $4 WHEN 'open' THEN NULL ELSE assignee END
        WHERE id=$1 AND ($3 IS DISTINCT FROM 'worked_on' OR assignee IS NULL OR assignee=$4)
        RETURNING `+issueFields, id, input.Text, input.Status, currentUser(r))
	updated, err := readIssue(row)
	if errors.Is(err, issueNotFound) && input.Status != nil && *input.Status == "worked_on" {
		var exists bool
		if err := a.db.QueryRowContext(r.Context(), "SELECT EXISTS (SELECT FROM issues WHERE id=$1)", id).Scan(&exists); err != nil {
			return nil, err
		}
		if exists {
			return nil, problem{409, "already_assigned", "Another user is assigned. Use issue assign for an explicit handoff."}
		}
	}
	return updated, err
}

func (a api) assignIssue(r *http.Request) (any, error) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	var input struct {
		Name string `json:"name"`
	}
	if err := decode(r, &input); err != nil {
		return nil, err
	}
	if !users.ValidName(input.Name) {
		return nil, invalid(users.ErrName.Error())
	}
	var active bool
	if err := a.db.QueryRowContext(r.Context(), "SELECT EXISTS (SELECT FROM users WHERE name=$1 AND token_hash IS NOT NULL)", input.Name).Scan(&active); err != nil {
		return nil, err
	}
	if !active {
		return nil, problem{404, "user_not_found", "No active user has that name."}
	}
	return readIssue(a.db.QueryRowContext(r.Context(), "UPDATE issues SET assignee=$2 WHERE id=$1 RETURNING "+issueFields, id, input.Name))
}

func (a api) unassignIssue(r *http.Request) (any, error) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return readIssue(a.db.QueryRowContext(r.Context(), `
		UPDATE issues SET assignee=NULL, status=CASE WHEN status='worked_on' THEN 'open' ELSE status END
		WHERE id=$1 RETURNING `+issueFields, id))
}

func (a api) listIssues(r *http.Request) (any, error) {
	q := r.URL.Query()
	status := q.Get("status")
	if q.Has("status") && !validStatus(status) {
		return nil, invalid("Expected open, worked_on, ready_for_review or complete.")
	}
	query := "SELECT " + issueFields + " FROM issues WHERE ($1 = '' OR status = $1)"
	args := []any{status}
	if q.Get("sprint") == "active" {
		query += ` AND id IN (SELECT issue_id FROM sprint_issues JOIN sprints
                            ON sprint_id=sprints.id WHERE ended_at IS NULL)`
	} else if q.Has("sprint") {
		id, err := parseID(q.Get("sprint"))
		if err != nil {
			return nil, err
		}
		query += ` AND id IN (SELECT issue_id FROM sprint_issues WHERE sprint_id=$2)`
		args = append(args, id)
	}
	for _, field := range []string{"assignee", "created_by"} {
		if q.Has(field) {
			if !users.ValidName(q.Get(field)) {
				return nil, invalid(users.ErrName.Error())
			}
			args = append(args, q.Get(field))
			query += fmt.Sprintf(" AND %s=$%d", field, len(args))
		}
	}
	rows, err := a.db.QueryContext(r.Context(), query+" ORDER BY id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	issues := []issue{}
	for rows.Next() {
		i, err := readIssue(rows)
		if err != nil {
			return nil, err
		}
		issues = append(issues, i)
	}
	return issues, rows.Err()
}
