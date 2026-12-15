package main

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"issue-tracker/internal/tui"
)

func snapshot(t *testing.T) string {
	t.Helper()
	var out, stderr bytes.Buffer
	if code := run([]string{"tui", "--print"}, strings.NewReader(""), &out, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("snapshot: exit %d: %s", code, stderr.String())
	}
	return out.String()
}

func TestSprintBoard(t *testing.T) {
	testTracker(t)
	c := trackerClient{os.Getenv("TRACKER_URL"), os.Getenv("TRACKER_TOKEN"), http.DefaultClient}
	if got := snapshot(t); got != "No active sprint.\n" {
		t.Fatal(got)
	}
	s, err := c.Start()
	if err != nil || s.ID == 0 {
		t.Fatal(s, err)
	}
	invoke(t, 0, "", "issue", "create", "backlog")
	i, err := c.Save(s.ID, 0, tui.Change{Text: "First line\nmore"})
	if err != nil || i.ID == 0 || i.CreatedBy != "Alice" {
		t.Fatal(i, err)
	}
	i, err = c.Save(s.ID, i.ID, tui.Change{Status: "worked_on"})
	if err != nil || i.Assignee != "Alice" {
		t.Fatal(i, err)
	}
	i, err = c.Save(s.ID, i.ID, tui.Change{Text: "Updated\nbody"})
	if err != nil || i.Status != "worked_on" {
		t.Fatal(i, err)
	}
	if got := strings.Join(strings.Fields(snapshot(t)), " "); got != "Sprint #1 · 1 issue ID STATUS ASSIGNEE ISSUE #2 worked_on Alice Updated" {
		t.Fatal(got)
	}
	ended, err := c.End(s.ID)
	if err != nil || ended.EndedAt == nil {
		t.Fatal(ended, err)
	}
	next, err := c.Start()
	if err != nil {
		t.Fatal(err)
	}
	list, err := c.Sprints()
	if err != nil || len(list) != 2 || list[0].ID != next.ID || list[0].EndedAt != nil || list[1].ID != s.ID || list[1].StartedAt.IsZero() || list[1].EndedAt == nil {
		t.Fatal(list, err)
	}
	past, err := c.Issues(s.ID)
	if err != nil || len(past) != 1 || past[0] != i {
		t.Fatal(past, err)
	}
	if _, err := c.End(s.ID); err == nil {
		t.Fatal("stale confirmation ended another sprint")
	}
	if active, err := c.Load(); err != nil || active.ID != next.ID {
		t.Fatal(active, err)
	}
	_, err = c.Save(s.ID, 0, tui.Change{Text: "stale"})
	var p *apiError
	if !errors.As(err, &p) || p.Code != "sprint_changed" {
		t.Fatal(err)
	}
	if got := invoke(t, 0, "", "issue", "list"); strings.Contains(got, "stale") {
		t.Fatal(got)
	}
	check(t, "[]", "issue", "list", "--sprint", "active")
}

func TestBoardBacklog(t *testing.T) {
	testTracker(t)
	c := trackerClient{os.Getenv("TRACKER_URL"), os.Getenv("TRACKER_TOKEN"), http.DefaultClient}
	a, err := c.Save(0, 0, tui.Change{Text: "one"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.Save(0, 0, tui.Change{Text: "two"})
	if err != nil {
		t.Fatal(err)
	}
	items, err := c.Issues(0)
	if err != nil || len(items) != 2 {
		t.Fatal(items, err)
	}
	s, err := c.Start()
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Add(s.ID, []int64{a.ID, 99}); err == nil {
		t.Fatal("accepted invalid batch")
	}
	check(t, "[]", "issue", "list", "--sprint", "active")
	if err = c.Add(s.ID, []int64{a.ID, b.ID}); err != nil {
		t.Fatal(err)
	}
	if active, err := c.Load(); err != nil || len(active.Issues) != 2 {
		t.Fatal(active, err)
	}
	if _, err = c.End(s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Start(); err != nil {
		t.Fatal(err)
	}
	if err = c.Add(s.ID, []int64{a.ID}); err == nil {
		t.Fatal("accepted stale batch")
	}
	check(t, "[]", "issue", "list", "--sprint", "active")
}
