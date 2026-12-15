package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
)

type issueClient struct {
	slowClient
	issues []Issue
	adds   chan []int64
	result chan error
}

func (c issueClient) Issues(id int64) ([]Issue, error) {
	if id != 0 {
		return c.slowClient.Issues(id)
	}
	return c.issues, nil
}
func (c issueClient) Add(id int64, ids []int64) error {
	c.adds <- append([]int64{id}, ids...)
	return <-c.result
}

func allBoard(t *testing.T) (*board, issueClient) {
	t.Helper()
	b, ch := testBoard(t)
	c := issueClient{slowClient{ch}, []Issue{
		{ID: 1, Text: "Fix login\nCafé access", Status: "open", Assignee: "Ling"},
		{ID: 2, Text: "Find logs", Status: "open", CreatedBy: "Jo"},
		b.rows[0].confirmed, b.rows[1].confirmed,
	}, make(chan []int64, 1), make(chan error, 1)}
	b.client = c
	b.special(tcell.KeyTab)
	receive(t, b.updates)()
	return b, c
}

func (b *board) typeKeys(s string) {
	for _, r := range s {
		b.press(r)
	}
}

func TestAllIssuesSearch(t *testing.T) {
	b, c := allBoard(t)
	if b.tab != allTab || b.all.rows[2] != b.rows[0] {
		t.Fatal("sprint row not shared")
	}
	for _, w := range []int{36, 52, 80, 120} {
		got := screenText(b, w, 18)
		for _, label := range []string{"All Issues", "Sprints", "[Tab]", "Fix login", "◆", "Space"} {
			if !strings.Contains(got, label) {
				t.Fatalf("missing %s at %d\n%s", label, w, got)
			}
		}
	}
	b.typeKeys("/FLG")
	if len(b.all.items()) != 2 || b.all.selected().confirmed.ID != 1 {
		t.Fatal("fuzzy match or ranking")
	}
	b.typeKeys(" JO")
	b.special(tcell.KeyEnter)
	if len(b.all.items()) != 1 || b.all.selected().confirmed.ID != 2 {
		t.Fatal("multi-field search")
	}
	b.press(' ')
	b.special(tcell.KeyEscape)
	if b.all.selected().confirmed.ID != 2 {
		t.Fatal("lost cursor on clear")
	}
	b.typeKeys("/cAFé lng")
	b.special(tcell.KeyEnter)
	b.special(tcell.KeyCtrlA)
	if got := screenText(b, 100, 20); !strings.Contains(got, "2 selected (1 hidden)") || !strings.Contains(got, "●") {
		t.Fatal(got)
	}
	b.press('/')
	b.special(tcell.KeyCtrlU)
	b.typeKeys("q43sn")
	if b.quitting || len(c.writes) > 0 || b.all.selected() != nil {
		t.Fatal("search triggered command or stale cursor")
	}
	b.special(tcell.KeyEscape)
	if b.all.query != "cAFé lng" {
		t.Fatal("cancel lost original filter")
	}
	b.special(tcell.KeyEscape)
	b.special(tcell.KeyEscape)
	if len(b.all.marked) > 0 || len(b.all.items()) != 4 {
		t.Fatal("clear")
	}
	b.typeKeys("/#10")
	b.special(tcell.KeyEnter)
	if len(b.all.items()) != 1 || b.all.selected() != b.rows[1] {
		t.Fatal("ID search")
	}
}

func TestBulkStatusAcrossTabs(t *testing.T) {
	b, c := allBoard(t)
	b.typeKeys("/open")
	b.special(tcell.KeyEnter)
	b.special(tcell.KeyCtrlA)
	b.typeKeys("s3")
	if b.pending() != 3 || b.rows[0].visible().Status != "ready_for_review" || b.all.selected() != nil {
		t.Fatal("bulk update was not optimistic")
	}
	b.special(tcell.KeyBacktab)
	if b.tab != currentTab || b.selected().visible().Status != "ready_for_review" {
		t.Fatal("lost status on tab switch")
	}
	for n := 0; n < 3; n++ {
		req := receive(t, c.writes)
		if req.change.Status != "ready_for_review" || req.id == 10 {
			t.Fatal(req)
		}
		if req.id == 2 {
			req.reply <- Issue{}
		} else {
			req.reply <- Issue{ID: req.id, Text: "saved", Status: "ready_for_review"}
		}
		receive(t, b.updates)()
	}
	if b.pending() != 0 || len(b.all.items()) != 1 || b.all.selected().confirmed.ID != 2 || b.rows[0].visible().Status != "ready_for_review" {
		t.Fatal("incorrect partial rollback")
	}
}

func TestSprintMultiAdd(t *testing.T) {
	b, c := allBoard(t)
	b.special(tcell.KeyCtrlA)
	b.press('m')
	if ids := receive(t, c.adds); !slices.Equal(ids, []int64{5, 1, 2}) {
		t.Fatal(ids)
	}
	if len(b.rows) != 4 || b.pending() != 1 {
		t.Fatal("expected optimistic membership")
	}
	c.result <- errors.New("sprint ended")
	receive(t, b.updates)()
	if len(b.rows) != 2 || len(b.all.rows) != 4 || b.pending() != 0 || b.message != "sprint ended" {
		t.Fatal("failed membership rollback")
	}
	b.typeKeys(" j m")
	if ids := receive(t, c.adds); !slices.Equal(ids, []int64{5, 1, 2}) {
		t.Fatal(ids)
	}
	c.result <- nil
	receive(t, b.updates)()
	if b.pending() != 0 || b.rows[2] != b.all.rows[0] || b.rows[3] != b.all.rows[1] {
		t.Fatal("successful membership failed")
	}
}

func TestBacklogCreate(t *testing.T) {
	b, c := allBoard(t)
	b.issueList.set(Sprint{}, nil)
	t.Setenv("VISUAL", `sh -c 'printf draft > "$1"' editor`)
	b.press('n')
	w := receive(t, c.writes)
	if w.id != 0 || w.sprint != 0 || b.all.selected().visible().Text != "draft" || len(b.rows) != 0 {
		t.Fatal(w)
	}
	w.reply <- Issue{ID: 11, Text: "draft", Status: "open"}
	receive(t, b.updates)()
	b.press('m')
	if len(c.adds) > 0 || b.all.selected().confirmed.ID != 11 {
		t.Fatal("backlog issue added with no sprint")
	}
}

func TestLargeSelectionAndRefresh(t *testing.T) {
	b, ch := testBoard(t)
	var issues []Issue
	for id := int64(1); id <= 50; id++ {
		issues = append(issues, Issue{ID: id, Text: "test issue", Status: "open"})
	}
	b.issueList.set(Sprint{ID: 5, Issues: issues}, nil)
	b.typeKeys("/tst")
	b.special(tcell.KeyEnter)
	b.special(tcell.KeyCtrlA)
	b.press('G')
	slices.Reverse(issues)
	b.issueList.set(Sprint{ID: 5, Issues: issues}, nil)
	if len(b.marked) != 50 || b.selected().confirmed.ID != 50 || b.cursor != 0 || b.query != "tst" {
		t.Fatal("refresh lost cursor, query or selection")
	}
	b.press('4')
	if b.pending() != 50 || b.inFlight != 8 {
		t.Fatal("unbounded requests or missing writes")
	}
	seen := map[int64]bool{}
	for range issues {
		w := receive(t, ch)
		if seen[w.id] || w.change.Status != "complete" {
			t.Fatal(w)
		}
		seen[w.id] = true
		w.reply <- Issue{ID: w.id, Text: "test issue", Status: "complete"}
		receive(t, b.updates)()
	}
	if b.pending() != 0 || b.inFlight != 0 || len(b.waiting) != 0 || len(b.marked) != 0 {
		t.Fatal("batch did not drain")
	}
}

func TestAllIssuesFirstVisitWhileCreating(t *testing.T) {
	b, ch := testBoard(t)
	t.Setenv("VISUAL", `sh -c 'printf saved > "$1"' editor`)
	b.press('n')
	w := receive(t, ch)
	// The insert is visible to GET before the POST has returned its ID.
	i := Issue{ID: 20, Text: "saved", Status: "open"}
	b.client = issueClient{slowClient: slowClient{ch}, issues: []Issue{i}}
	b.special(tcell.KeyTab)
	receive(t, b.updates)()
	w.reply <- i
	receive(t, b.updates)()
	if len(b.all.rows) != 3 || b.all.rows[2] != b.rows[2] || b.all.rows[2].confirmed.ID != 20 {
		t.Fatal("new issue missing or duplicated")
	}
}
