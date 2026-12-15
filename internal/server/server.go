// Package server exposes the tracker over a bearer-authenticated JSON API.
package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"issue-tracker/internal/users"
)

type api struct{ db *sql.DB }

type problem struct {
	status  int
	Code    string `json:"error"`
	Message string `json:"message"`
}

func (p problem) Error() string { return p.Message }

func invalid(message string) problem {
	return problem{400, "invalid_input", message}
}

type endpoint func(*http.Request) (any, error)

type userKey struct{}

func currentUser(r *http.Request) string {
	return r.Context().Value(userKey{}).(string)
}

func New(db *sql.DB) http.Handler {
	a := api{db}
	mux := http.NewServeMux()
	mux.Handle("GET /users/me", endpoint(func(r *http.Request) (any, error) {
		return map[string]string{"name": currentUser(r)}, nil
	}))
	mux.Handle("GET /users", endpoint(a.listUsers))
	mux.Handle("GET /issues", endpoint(a.listIssues))
	mux.Handle("POST /issues", endpoint(a.createIssue))
	mux.Handle("GET /issues/{id}", endpoint(a.getIssue))
	mux.Handle("PATCH /issues/{id}", endpoint(a.updateIssue))
	mux.Handle("PUT /issues/{id}/assignee", endpoint(a.assignIssue))
	mux.Handle("DELETE /issues/{id}/assignee", endpoint(a.unassignIssue))
	mux.Handle("GET /sprints", endpoint(a.listSprints))
	mux.Handle("GET /sprints/active", endpoint(a.currentSprint))
	mux.Handle("POST /sprints", endpoint(a.startSprint))
	mux.Handle("POST /sprints/active/end", endpoint(a.endSprint))
	mux.Handle("POST /sprints/active/issues", endpoint(a.addIssues))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			token = ""
		}
		name, err := users.Authenticate(r.Context(), db, token)
		if errors.Is(err, sql.ErrNoRows) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			respond(w, 401, problem{401, "unauthorized", "A valid tracker token is required."})
			return
		}
		if err != nil {
			respond(w, 500, problem{500, "database_error", "Cannot verify the tracker token."})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, name)))
	})
}

func (a api) listUsers(r *http.Request) (any, error) {
	rows, err := a.db.QueryContext(r.Context(), "SELECT name, token_hash IS NOT NULL FROM users ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type user struct {
		Name   string `json:"name"`
		Active bool   `json:"active"`
	}
	result := []user{}
	for rows.Next() {
		var u user
		if err := rows.Scan(&u.Name, &u.Active); err != nil {
			return nil, err
		}
		result = append(result, u)
	}
	return result, rows.Err()
}

func respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

func (f endpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	value, err := f(r)
	if err == nil {
		respond(w, 200, value)
		return
	}
	p, ok := err.(problem)
	if !ok {
		p = problem{500, "database_error", "The database operation failed."}
	}
	respond(w, p.status, p)
}

func decode(r *http.Request, dest any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if d.Decode(dest) != nil || d.Decode(new(any)) != io.EOF {
		return invalid("Expected one JSON object with supported fields, up to 1 MiB.")
	}
	return nil
}

func parseID(s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id < 1 {
		return 0, invalid("Expected a positive numeric ID.")
	}
	return id, nil
}
