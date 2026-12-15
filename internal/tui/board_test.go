package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
)

type request struct {
	sprint, id int64
	change     Change
	reply      chan Issue
}

type slowClient struct {
	writes chan request
}

func (c slowClient) Load() (Sprint, error)  { return Sprint{ID: 1}, nil }
func (c slowClient) Start() (Sprint, error) { return Sprint{ID: 2}, nil }
func (c slowClient) Save(sprint, id int64, change Change) (Issue, error) {
	req := request{sprint, id, change, make(chan Issue, 1)}
	c.writes <- req
	i := <-req.reply
	if i.ID == 0 {
		return i, errors.New("rejected")
	}
	return i, nil
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for board")
	}
	var zero T
	return zero
}

func testBoard(t *testing.T) (*board, chan request) {
	t.Helper()
	s := tcell.NewSimulationScreen("UTF-8")
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	ch := make(chan request, 10)
	b := &board{client: slowClient{ch}, screen: s, issueList: issueList{loaded: true, sprint: 5}, updates: make(chan func(), 10), done: make(chan struct{})}
	t.Cleanup(func() { close(b.done); s.Fini() })
	b.rows = []*row{{confirmed: Issue{ID: 9, Text: "one\ndetails", Status: "open"}}, {confirmed: Issue{ID: 10, Text: "two", Status: "complete"}}}
	return b, ch
}

func (b *board) press(r rune) { b.key(tcell.NewEventKey(tcell.KeyRune, r, 0)) }

func TestOptimisticStatus(t *testing.T) {
	b, ch := testBoard(t)
	b.refresh()
	b.press('s')
	b.press('j')
	b.key(tcell.NewEventKey(tcell.KeyEnter, 0, 0))
	first := receive(t, ch)
	if b.selected().visible().Status != "worked_on" || first.change.Status != "worked_on" || first.id != 9 {
		t.Fatal(first)
	}
	receive(t, b.updates)() // Stale read while the status write is in flight.
	if len(b.rows) != 2 {
		t.Fatal("refresh replaced pending row")
	}
	b.press('3')
	b.press('j')
	b.press('1')
	second := receive(t, ch)
	if second.id != 10 || b.rows[0].visible().Status != "ready_for_review" {
		t.Fatal("blocked navigation or out-of-order writes")
	}
	b.press('q')
	if !b.quitting || b.pending() == 0 {
		t.Fatal("should drain pending changes")
	}
	second.reply <- Issue{}
	receive(t, b.updates)()
	if b.quitting || b.selected().visible().Status != "complete" || !strings.Contains(b.message, "rejected") {
		t.Fatal("failed status did not roll back")
	}
	first.reply <- Issue{}
	receive(t, b.updates)()
	third := receive(t, ch)
	if third.change.Status != "ready_for_review" || b.rows[0].visible().Status != "ready_for_review" {
		t.Fatal("lost newer status")
	}
	result := Issue{ID: 9, Status: "ready_for_review", Assignee: "Pat"}
	third.reply <- result
	receive(t, b.updates)()
	if b.rows[0].visible() != result || b.pending() != 0 {
		t.Fatal("failed to reconcile response")
	}
}

func TestCreateAndResave(t *testing.T) {
	b, ch := testBoard(t)
	e := &editSession{path: filepath.Join(t.TempDir(), "draft.md")}
	save := func(text string) {
		if err := os.WriteFile(e.path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		b.saveFile(e)
	}
	save("  \n")
	if len(b.rows) != 2 {
		t.Fatal("created empty issue")
	}
	save("Draft")
	post := receive(t, ch)
	save("Revision")
	save("Final\n")
	save("Final\n")
	if post.id != 0 || post.sprint != 5 || b.selected().visible().Text != "Final\n" || b.pending() != 2 {
		t.Fatal(post)
	}
	e.closed = true
	post.reply <- Issue{ID: 22, Text: "Draft", Status: "open"}
	receive(t, b.updates)()
	patch := receive(t, ch)
	if patch.id != 22 || patch.change.Text != "Final\n" {
		t.Fatal(patch)
	}
	patch.reply <- Issue{}
	receive(t, b.updates)()
	if b.selected().visible().Text != "Draft" || len(b.recovery) != 1 {
		t.Fatal("lost failed draft")
	}
	if data, err := os.ReadFile(b.recovery[0]); err != nil || string(data) != "Final\n" {
		t.Fatal(err)
	}
}

func TestRejectedCreate(t *testing.T) {
	b, ch := testBoard(t)
	e := &editSession{path: filepath.Join(t.TempDir(), "draft.md")}
	for _, text := range []string{"first", "second"} {
		if err := os.WriteFile(e.path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		b.saveFile(e)
	}
	e.closed = true
	b.press('2')
	receive(t, ch).reply <- Issue{}
	receive(t, b.updates)()
	if len(b.rows) != 2 || b.cursor != 1 || b.pending() != 0 || len(b.recovery) != 1 || len(ch) != 0 {
		t.Fatal("rejected create left a pending row or retried")
	}
}

func TestBoardLayout(t *testing.T) {
	b, _ := testBoard(t)
	for _, width := range []int{36, 80, 120} {
		out := screenText(b, width, 24)
		for _, part := range []string{"Sprint #5", "Open", "one", "details", "Complete", "two"} {
			if !strings.Contains(out, part) {
				t.Fatalf("missing %s at width %d", part, width)
			}
		}
	}
}

func TestExternalEditor(t *testing.T) {
	b, ch := testBoard(t)
	t.Setenv("VISUAL", `sh -c 'printf "edited" >> "$1"' editor`)
	b.key(tcell.NewEventKey(tcell.KeyEnter, 0, 0))
	w := receive(t, ch)
	if w.id != 9 || w.change.Text != "one\ndetailsedited" {
		t.Fatal(w)
	}
	path := b.selected().queue[0].editor.path
	w.reply <- Issue{ID: 9, Text: w.change.Text, Status: "open"}
	receive(t, b.updates)()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("editor file was not removed")
	}
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "true")
	b.press('n')
	b.press('e')
	if len(ch) != 0 || len(b.rows) != 2 {
		t.Fatal("unchanged or blank file was submitted")
	}
}

// The editor waits for the server to see its first save before replacing the
// file. An implementation which only reads on exit will hit the deadline.
func TestSaveWhileEditorIsOpen(t *testing.T) {
	b, ch := testBoard(t)
	dir := t.TempDir()
	t.Setenv("SAVED", filepath.Join(dir, "ack"))
	t.Setenv("VISUAL", `sh -c '
		printf first > "$1"
		for n in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do
			if test -f "$SAVED"; then
				printf final > "$1.tmp" && mv "$1.tmp" "$1"
				exit
			fi
			sleep 0.1
		done
		exit 1
	' editor`)
	closed := make(chan struct{})
	go func() { b.press('n'); close(closed) }()
	create := receive(t, ch)
	create.reply <- Issue{ID: 99, Text: "first", Status: "open"}
	if err := os.WriteFile(filepath.Join(dir, "ack"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	receive(t, closed)
	if b.selected().confirmed.ID == 0 {
		receive(t, b.updates)()
	}
	patch := receive(t, ch)
	if create.id != 0 || create.change.Text != "first" || patch.id != 99 || patch.change.Text != "final" {
		t.Fatal(create, patch)
	}
	patch.reply <- Issue{ID: 99, Text: "final", Status: "open"}
	receive(t, b.updates)()
	if len(b.rows) != 3 || b.pending() != 0 || b.selected().visible().Text != "final" {
		t.Fatal("save failed")
	}
}

func (c slowClient) Add(int64, []int64) error { return nil }
