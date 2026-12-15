package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"issue-tracker/internal/server"
	"issue-tracker/internal/users"
)

func invoke(t *testing.T, want int, input string, args ...string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	got := run(args, strings.NewReader(input), &stdout, &stderr)
	if got != want {
		t.Fatalf("%v: exit %d, want %d, stdout=%q stderr=%q", args, got, want, stdout.String(), stderr.String())
	}
	result, empty := &stdout, &stderr
	if want != 0 {
		result, empty = empty, result
	}
	if empty.Len() != 0 || !json.Valid(result.Bytes()) {
		t.Fatalf("%v: expected JSON on one stream, stdout=%q stderr=%q", args, stdout.String(), stderr.String())
	}
	return strings.TrimSpace(result.String())
}

func check(t *testing.T, want string, args ...string) {
	t.Helper()
	if got := invoke(t, 0, "", args...); got != want {
		t.Fatalf("%v: got %s, want %s", args, got, want)
	}
}
func failure(t *testing.T, code string, args ...string) {
	t.Helper()
	if got := invoke(t, 1, "", args...); !strings.Contains(got, `"error":"`+code+`"`) {
		t.Fatalf("%v: got %s", args, got)
	}
}

func TestClientDotEnv(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(wd); err != nil {
			t.Error(err)
		}
	})
	for _, key := range []string{"TRACKER_TOKEN", "TRACKER_URL"} {
		t.Setenv(key, "") // Restore the original environment after the test.
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	writeEnv := func(contents string) {
		t.Helper()
		if err := os.WriteFile(".env", []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users/me":
			json.NewEncoder(w).Encode(r.Header.Get("Authorization"))
		case "/sprints/active":
			if r.Header.Get("Authorization") != "Bearer file-token" {
				t.Error("missing board token")
			}
			http.Error(w, `{"error":"no_active_sprint"}`, http.StatusNotFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	invoke(t, 2, "", "user", "me")
	writeEnv("# Personal settings\nTRACKER_TOKEN='file-token'\nTRACKER_URL=" + srv.URL + "/\n")
	check(t, `"Bearer file-token"`, "user", "me")
	if got := snapshot(t); got != "No active sprint.\n" {
		t.Fatal(got)
	}
	if _, ok := os.LookupEnv("TRACKER_TOKEN"); ok {
		t.Fatal("file token leaked into process environment")
	}
	t.Setenv("TRACKER_TOKEN", "shell-token")
	check(t, `"Bearer shell-token"`, "user", "me")
	writeEnv("TRACKER_URL=http://example.org\n")
	invoke(t, 2, "", "user", "me")
	writeEnv("TRACKER_TOKEN='secret")
	if got := invoke(t, 2, "", "user", "me"); strings.Contains(got, "secret") || !strings.Contains(got, ".env") {
		t.Fatal(got)
	}
	t.Setenv("TRACKER_URL", srv.URL)
	check(t, `"Bearer shell-token"`, "user", "me")
}

func TestClientErrors(t *testing.T) {
	t.Setenv("TRACKER_TOKEN", "")
	invoke(t, 2, "", "issue", "list")
	t.Setenv("TRACKER_TOKEN", "test")
	t.Setenv("TRACKER_URL", "http://example.org")
	if got := invoke(t, 2, "", "issue", "list"); !strings.Contains(got, `"error":"configuration"`) {
		t.Fatal(got)
	}
	for _, args := range [][]string{
		{"issue", "create", "\t "},
		{"issue", "get", "../sprints"},
		{"sprint", "add", "9", "0"},
		{"sprint", "end", "extra"},
		{"issue", "list", "--unknown"},
	} {
		if got := invoke(t, 2, "", args...); !strings.Contains(got, `"error":"usage"`) {
			t.Fatalf("%v: got %s", args, got)
		}
	}
}

func TestMissingCredentials(t *testing.T) {
	srv := httptest.NewServer(server.New(nil))
	defer srv.Close()
	t.Setenv("TRACKER_URL", srv.URL)
	t.Setenv("TRACKER_TOKEN", "wrong")
	if result := invoke(t, 1, "", "sprint", "start"); !strings.Contains(result, `"error":"unauthorized"`) {
		t.Fatal(result)
	}
}

func TestValidation(t *testing.T) {
	testTracker(t)
	for _, args := range [][]string{
		{"issue", "status", "1", "closed"},
		{"issue", "list", "--sprint", "0"},
		{"issue", "list", "--status", "unknown"},
		{"issue", "edit", "1", "\x00"},
	} {
		if result := invoke(t, 1, "", args...); !strings.Contains(result, `"error":"invalid_input"`) {
			t.Fatal(result)
		}
	}
}

func testTracker(t *testing.T) *sql.DB {
	t.Helper()
	if os.Getenv("TRACKER_TEST_DB") != "1" {
		t.Skip("run make test for PostgreSQL integration")
	}
	// Keep all tables on a single connection, isolated from the user's tracker.
	db, err := sql.Open("postgres", "search_path=pg_temp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	schema, err := os.ReadFile("../../db/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(schema)); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.New(db))
	t.Cleanup(srv.Close)
	t.Setenv("TRACKER_URL", srv.URL)
	alice, err := users.Manage(context.Background(), db, "create", "Alice")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACKER_TOKEN", alice.Token)
	return db
}

func TestWorkflow(t *testing.T) {
	testTracker(t)

	check(t, "[]", "issue", "list")
	check(t, "[]", "sprint", "list")
	failure(t, "no_active_sprint", "sprint", "add", "1")
	failure(t, "issue_not_found", "issue", "get", "1")
	first := invoke(t, 0, "one\ntwo\n", "issue", "create", "-")
	if first != `{"id":1,"text":"one\ntwo\n","status":"open","created_by":"Alice","assignee":null}` {
		t.Fatal(first)
	}
	check(t, first, "issue", "get", "1")
	check(t, `{"id":2,"text":"other","status":"open","created_by":"Alice","assignee":null}`, "issue", "create", "other")
	active := invoke(t, 0, "", "sprint", "start")
	check(t, active, "sprint", "current")
	failure(t, "sprint_active", "sprint", "start")
	failure(t, "issue_not_found", "sprint", "add", "1", "999")
	check(t, "[]", "issue", "list", "--sprint", "active")
	added := invoke(t, 0, "", "sprint", "add", "1", "2")
	check(t, added, "sprint", "add", "1", "2")
	check(t, `{"id":1,"text":"one\ntwo\n","status":"worked_on","created_by":"Alice","assignee":"Alice"}`, "issue", "status", "1", "worked_on")
	check(t, `{"id":1,"text":"edited","status":"worked_on","created_by":"Alice","assignee":"Alice"}`, "issue", "edit", "1", "edited")
	review := `{"id":1,"text":"edited","status":"ready_for_review","created_by":"Alice","assignee":"Alice"}`
	check(t, review, "issue", "status", "1", "ready_for_review")
	check(t, "["+review+"]", "issue", "list", "--sprint", "active", "--status", "ready_for_review")
	check(t, `{"id":1,"text":"edited","status":"complete","created_by":"Alice","assignee":"Alice"}`, "issue", "status", "1", "complete")
	ended := invoke(t, 0, "", "sprint", "end")
	if strings.Contains(ended, `"ended_at":null`) {
		t.Fatal(ended)
	}
	failure(t, "no_active_sprint", "sprint", "end")
	failure(t, "no_active_sprint", "sprint", "current")
	next := invoke(t, 0, "", "sprint", "start")
	check(t, "["+next+","+ended+"]", "sprint", "list")
	check(t, "[]", "issue", "list", "--sprint", "active")
	invoke(t, 0, "", "sprint", "add", "2")
	check(t, `[{"id":2,"text":"other","status":"open","created_by":"Alice","assignee":null}]`, "issue", "list", "--sprint", "1", "--status", "open")
}

func TestUsersAndAssignments(t *testing.T) {
	db := testTracker(t)
	ctx := context.Background()
	alice := os.Getenv("TRACKER_TOKEN")
	manage := func(action string) string {
		t.Helper()
		u, err := users.Manage(ctx, db, action, "Bob Jones")
		if err != nil {
			t.Fatal(err)
		}
		if u.Active != (action != "revoke") || u.Active != (len(u.Token) == 64) {
			t.Fatal("unexpected credential state")
		}
		return u.Token
	}
	bob := manage("create")
	if _, err := users.Manage(ctx, db, "create", "Bob Jones"); err != users.ErrExists {
		t.Fatal("duplicate account accepted")
	}
	var stored []byte
	if err := db.QueryRow("SELECT token_hash FROM users WHERE name='Bob Jones'").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(bob))
	if !bytes.Equal(stored, sum[:]) {
		t.Fatal("unexpected stored credential")
	}

	check(t, `[{"name":"Alice","active":true},{"name":"Bob Jones","active":true}]`, "user", "list")
	check(t, `{"name":"Alice"}`, "user", "me")
	open := `{"id":1,"text":"task","status":"open","created_by":"Alice","assignee":null}`
	check(t, open, "issue", "create", "task")
	t.Setenv("TRACKER_TOKEN", bob)
	check(t, `{"name":"Bob Jones"}`, "user", "me")
	claimed := `{"id":1,"text":"task","status":"worked_on","created_by":"Alice","assignee":"Bob Jones"}`
	check(t, claimed, "issue", "status", "1", "worked_on")
	check(t, "["+claimed+"]", "issue", "list", "--assignee", "Bob Jones", "--created-by", "Alice")
	check(t, "[]", "issue", "list", "--created-by", "Bob Jones")
	for _, method := range []string{"POST", "PATCH"} {
		path := "/issues"
		if method == "PATCH" {
			path += "/1"
		}
		req, err := http.NewRequest(method, os.Getenv("TRACKER_URL")+path, strings.NewReader(`{"text":"task","created_by":"Bob Jones"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+bob)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 400 {
			t.Fatal("client was allowed to supply a creator")
		}
	}

	t.Setenv("TRACKER_TOKEN", alice)
	failure(t, "already_assigned", "issue", "status", "1", "worked_on")
	failure(t, "user_not_found", "issue", "assign", "1", "Nobody")
	check(t, claimed, "issue", "get", "1")
	check(t, open, "issue", "unassign", "1")
	check(t, strings.Replace(open, "null", `"Bob Jones"`, 1), "issue", "assign", "1", "Bob Jones")
	check(t, open, "issue", "status", "1", "open")
	invoke(t, 0, "", "issue", "status", "1", "worked_on")
	check(t, claimed, "issue", "assign", "1", "Bob Jones")
	replacement := manage("rotate")
	t.Setenv("TRACKER_TOKEN", bob)
	failure(t, "unauthorized", "user", "me")
	t.Setenv("TRACKER_TOKEN", replacement)
	check(t, `{"name":"Bob Jones"}`, "user", "me")
	manage("revoke")
	failure(t, "unauthorized", "issue", "list")
	t.Setenv("TRACKER_TOKEN", alice)
	check(t, claimed, "issue", "get", "1")
	failure(t, "user_not_found", "issue", "assign", "1", "Bob Jones")
}
