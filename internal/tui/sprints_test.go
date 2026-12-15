package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
)

func (c slowClient) Sprints() ([]Sprint, error) {
	ended := time.Now()
	return []Sprint{{ID: 5, StartedAt: ended}, {ID: 4, StartedAt: ended.Add(-time.Hour), EndedAt: &ended}}, nil
}

func (c slowClient) Issues(id int64) ([]Issue, error) {
	return []Issue{{ID: 20, Text: fmt.Sprintf("From sprint %d", id), Status: "complete"}}, nil
}

func (c slowClient) End(id int64) (Sprint, error) {
	ended := time.Now()
	return Sprint{ID: id, EndedAt: &ended}, nil
}

func (b *board) special(code tcell.Key) { b.key(tcell.NewEventKey(code, 0, 0)) }

func screenText(b *board, w, h int) string {
	s := b.screen.(tcell.SimulationScreen)
	s.SetSize(w, h)
	b.draw()
	cells, _, _ := s.GetContents()
	var out strings.Builder
	for i, c := range cells {
		if i > 0 && i%w == 0 {
			out.WriteByte('\n')
		}
		out.WriteString(string(c.Runes))
	}
	return out.String()
}

func TestSprintTab(t *testing.T) {
	b, ch := testBoard(t)
	b.special(tcell.KeyBacktab)
	receive(t, b.updates)()
	for _, w := range []int{36, 52, 80, 120} {
		got := screenText(b, w, 14)
		for _, part := range []string{"Issues", "Sprints", "[Tab]", "Active", "Ended", "end sprint"} {
			if !strings.Contains(got, part) {
				t.Fatalf("missing %s at %d\n%s", part, w, got)
			}
		}
	}
	b.press('n')
	if b.changing {
		t.Fatal("started a second active sprint")
	}
	b.press('j')
	b.press('e')
	if b.history.confirm != 0 {
		t.Fatal("ending historical sprint")
	}
	b.special(tcell.KeyEnter)
	receive(t, b.updates)()
	if got := screenText(b, 80, 20); !strings.Contains(got, "From sprint 4") || !strings.Contains(got, "Read-only") {
		t.Fatal(got)
	}
	t.Setenv("VISUAL", "true")
	for _, k := range "sen42" {
		b.press(k)
	}
	if len(ch) != 0 || b.picker != 0 || b.sprint != 5 || len(b.rows) != 2 {
		t.Fatal("history is writable or replaced active sprint")
	}
	b.special(tcell.KeyEscape)
	if b.history.cursor != 1 || b.history.detail != nil {
		t.Fatal("lost selection")
	}
	b.press('k')
	b.press('e')
	if got := screenText(b, 80, 14); !strings.Contains(got, "End sprint #5?") {
		t.Fatal(got)
	}
	b.special(tcell.KeyEscape)
	if b.history.confirm != 0 || b.changing {
		t.Fatal("did not cancel")
	}
	b.press('e')
	b.press('y')
	receive(t, b.updates)()
	if b.sprint != 0 || len(b.rows) != 0 || b.history.active() != 0 || b.history.entries[0].ID != 5 {
		t.Fatal("did not end sprint")
	}
	b.press('n')
	receive(t, b.updates)()
	if b.sprint != 2 || b.history.active() != 2 || len(b.history.entries) != 3 {
		t.Fatal("did not create sprint")
	}
	b.special(tcell.KeyEnter)
	if b.tab == sprintsTab {
		t.Fatal("did not open active sprint")
	}
	receive(t, b.updates)()
}

func TestHistoryDuringSave(t *testing.T) {
	b, ch := testBoard(t)
	b.press('2')
	w := receive(t, ch)
	b.special(tcell.KeyBacktab)
	receive(t, b.updates)()
	b.press('e')
	if b.history.confirm != 0 {
		t.Fatal("allowed end with pending edits")
	}
	b.press('j')
	b.special(tcell.KeyEnter)
	b.special(tcell.KeyTab)
	receive(t, b.updates)()
	if b.tab == sprintsTab || b.history.detail != nil || b.pending() != 1 {
		t.Fatal("late history reply changed the board")
	}
	w.reply <- Issue{ID: 9, Text: "saved", Status: "worked_on"}
	receive(t, b.updates)()
	if b.selected().visible().Text != "saved" {
		t.Fatal("lost pending edit")
	}
}
