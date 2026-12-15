// Package tui provides the active sprint board and its plain-text snapshot.
package tui

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"golang.org/x/term"
)

type Issue struct {
	ID                     int64
	Text, Status, Assignee string
	CreatedBy              string `json:"created_by"`
}

type Sprint struct {
	ID        int64
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at"`
	Issues    []Issue
}

type Change struct {
	Text     string `json:"text,omitempty"`
	Status   string `json:"status,omitempty"`
	SprintID int64  `json:"sprint_id,omitempty"`
}

type Client interface {
	Load() (Sprint, error)
	Sprints() ([]Sprint, error)
	Issues(id int64) ([]Issue, error) // Zero lists every issue.
	Add(sprintID int64, ids []int64) error
	Start() (Sprint, error)
	End(id int64) (Sprint, error)
	Save(sprintID, id int64, change Change) (Issue, error)
}

var statuses = []string{"open", "worked_on", "ready_for_review", "complete"}

type write struct {
	Change
	editor *editSession
}

type row struct {
	confirmed    Issue
	queue        []write
	createSprint int64
	searchSource Issue
	fields       []string
}

// Replay outstanding writes over the last server response. Rejecting a write
// drops just that change without overwriting newer user input.
func (r *row) visible() Issue {
	i := r.confirmed
	for _, w := range r.queue {
		if w.Text != "" {
			i.Text = w.Text
		}
		if w.Status != "" {
			i.Status = w.Status
			switch w.Status {
			case "open":
				i.Assignee = ""
			case "worked_on":
				if i.Assignee == "" {
					i.Assignee = "you"
				}
			}
		}
	}
	return i
}

type issueList struct {
	navigation
	sprint          int64
	rows            []*row
	loaded, loading bool
	query, previous string
	searching       bool
	matches         []*row
	marked          map[int64]bool
}

type tab int

const (
	currentTab tab = iota
	allTab
	sprintsTab
)

type board struct {
	client  Client
	screen  tcell.Screen
	updates chan func()
	done    chan struct{}

	issueList
	all         issueList
	tab         tab
	outstanding int
	inFlight    int
	waiting     []*row
	adding      map[*row]bool
	history     sprintBrowser
	changing    bool
	picker      int // 0 is closed, otherwise a 1-based status index
	quitting    bool
	revision    int
	message     string
	recovery    []string
	terminalErr error
}

// Only the event loop mutates the board, including when an editor owns the TTY.
func (b *board) post(apply func()) {
	select {
	case b.updates <- apply:
	case <-b.done:
	}
}

func (b *board) listView() *issueList {
	if b.tab == allTab {
		return &b.all
	}
	if b.tab == sprintsTab {
		return b.history.detail
	}
	return &b.issueList
}

func (l *issueList) selected() *row {
	items := l.items()
	if len(items) == 0 {
		return nil
	}
	return items[l.cursor]
}

func (b *board) pending() int { return b.outstanding }

func (b *board) refilter() {
	for _, l := range []*issueList{&b.issueList, &b.all} {
		if l.query != "" {
			l.filter(l.selected())
		}
	}
}

func (l *issueList) set(s Sprint, shared []*row) {
	if l.loaded && l.sprint != s.ID {
		*l = issueList{sprint: s.ID}
	}
	l.sprint = s.ID
	focus := l.selected()
	index := make(map[int64]*row, len(l.rows)+len(shared))
	for _, r := range l.rows {
		index[r.confirmed.ID] = r
	}
	for _, r := range shared {
		index[r.confirmed.ID] = r
	}
	l.rows = nil
	marked := make(map[int64]bool)
	for _, i := range s.Issues {
		r := index[i.ID]
		if r == nil {
			r = &row{}
		}
		r.confirmed = i
		if l.marked[i.ID] {
			marked[i.ID] = true
		}
		l.rows = append(l.rows, r)
	}
	l.marked, l.loaded, l.loading = marked, true, false
	l.filter(focus)
}

func (b *board) refresh() {
	if b.loading || b.changing || b.pending() > 0 {
		return
	}
	b.loading = true
	rev := b.revision
	go func() {
		s, err := b.client.Load()
		b.post(func() {
			// A refresh begun before a local change must not undo it.
			if rev != b.revision {
				b.loading = false
				if !b.loaded && b.pending() == 0 {
					b.refresh()
				}
				return
			}
			b.loading = false
			if err != nil {
				b.message = err.Error()
				return
			}
			b.issueList.set(s, b.all.rows)
			if b.all.query != "" {
				b.all.filter(b.all.selected())
			}
			b.picker = 0
		})
	}()
}

func (b *board) enqueue(r *row, w write) {
	b.revision++
	// Consecutive saves can replace a queued (never an in-flight) draft.
	n := len(r.queue)
	if n > 1 && w.editor != nil && r.queue[n-1].editor == w.editor {
		r.queue[n-1] = w
		return
	}
	if w.editor != nil {
		w.editor.pending++
	}
	b.outstanding++
	r.queue = append(r.queue, w)
	if n == 0 {
		b.send(r)
	}
}

func (b *board) send(r *row) {
	// A large selection should not open a connection per issue.
	if b.inFlight >= 8 {
		b.waiting = append(b.waiting, r)
		return
	}
	b.inFlight++
	w, id, sprint := r.queue[0], r.confirmed.ID, r.createSprint
	go func() {
		result, err := b.client.Save(sprint, id, w.Change)
		b.post(func() {
			b.inFlight--
			if len(b.waiting) > 0 {
				next := b.waiting[0]
				b.waiting[0] = nil
				b.waiting = b.waiting[1:]
				b.send(next)
			}
			before := r.visible()
			r.queue = r.queue[1:]
			b.resolve(w, err)
			if err == nil {
				r.confirmed = result
				if id == 0 && b.all.loaded {
					// The first All Issues fetch may have seen the insert
					// before we received the ID for our temporary row.
					focus := b.all.selected()
					b.all.rows = slices.DeleteFunc(b.all.rows, func(item *row) bool {
						return item != r && item.confirmed.ID == result.ID
					})
					b.all.filter(focus)
				}
			} else if id == 0 {
				b.rejectCreate(r, err)
				return
			} else {
				b.message = fmt.Sprintf("#%d · %s", id, err)
			}
			if before != r.visible() {
				b.refilter()
			}
			if len(r.queue) > 0 {
				b.send(r)
			}
		})
	}()
}

func (b *board) resolve(w write, err error) {
	b.outstanding--
	if !b.loaded && b.pending() == 0 {
		b.refresh()
	}
	if err != nil {
		b.quitting = false
	}
	if e := w.editor; e != nil {
		e.pending--
		e.failed = err != nil
		b.finishFile(e)
	}
}

// Never retry a POST automatically. Its response may have been lost.
func (b *board) rejectCreate(r *row, err error) {
	b.message = "Create failed · " + err.Error()
	for _, w := range r.queue {
		b.resolve(w, err)
	}
	r.queue = nil
	for _, l := range []*issueList{&b.issueList, &b.all} {
		focus := l.selected()
		l.rows = slices.DeleteFunc(l.rows, func(item *row) bool { return item == r })
		l.filter(focus)
	}
	b.picker = 0
}

func (b *board) status(number int) {
	b.picker = 0
	l := b.listView()
	status := statuses[number-1]
	for _, r := range l.targets() {
		i := r.visible()
		if status != i.Status || (status == "open" && i.Assignee != "") {
			b.enqueue(r, write{Change: Change{Status: status}})
		}
	}
	clear(l.marked)
	b.refilter()
}

func (b *board) key(k *tcell.EventKey) {
	b.message = ""
	b.quitting = false
	key := k.Rune()
	if k.Key() != tcell.KeyRune {
		key = 0
	}
	if b.picker > 0 {
		switch {
		case k.Key() == tcell.KeyEscape || key == 'q' || key == 's':
			b.picker = 0
		case k.Key() == tcell.KeyUp || key == 'k':
			b.picker = max(1, b.picker-1)
		case k.Key() == tcell.KeyDown || key == 'j':
			b.picker = min(len(statuses), b.picker+1)
		case k.Key() == tcell.KeyEnter:
			b.status(b.picker)
		case key >= '1' && key <= '4':
			b.status(int(key - '0'))
		}
		return
	}
	if b.history.confirm != 0 {
		id := b.history.confirm
		b.history.confirm = 0
		if key == 'y' || key == 'Y' {
			b.changeSprint(id)
		}
		return
	}
	l := b.listView()
	if l != nil && l.searching && (k.Key() == tcell.KeyTab || k.Key() == tcell.KeyBacktab) {
		l.searching = false
	}
	if l != nil && l.searching {
		l.searchKey(k.Key(), key)
		return
	}
	switch {
	case key == 'q' || k.Key() == tcell.KeyCtrlC:
		b.quitting = true
		b.message = "Saving before quit… · Esc to cancel"
	case k.Key() == tcell.KeyTab:
		b.switchTab((b.tab + 1) % 3)
	case k.Key() == tcell.KeyBacktab:
		b.switchTab((b.tab + 2) % 3)
	case key == '/' && l != nil:
		l.searching, l.previous = true, l.query
	case k.Key() == tcell.KeyEscape && l != nil && l.query != "":
		focus := l.selected()
		l.query = ""
		l.filter(focus)
	case b.tab == sprintsTab:
		b.sprintKey(k.Key(), key)
	case b.changing:
		return
	case key == 'r':
		b.refresh()
		if b.tab == allTab {
			b.loadAll()
		}
	case key == 'S' && b.loaded && b.sprint == 0:
		b.changeSprint(0)
	case (key == 'n' || key == 'a') && (b.tab == allTab && l.loaded || b.sprint != 0 && b.tab == currentTab):
		b.edit(nil)
	case k.Key() == tcell.KeyEscape:
		clear(l.marked)
	case key == ' ' || k.Key() == tcell.KeyCtrlA:
		l.selectRows(k.Key() == tcell.KeyCtrlA)
	case key == 'm' && b.tab == allTab:
		b.addToSprint()
	case key == 's':
		if targets := l.targets(); len(targets) > 0 {
			b.picker = slices.Index(statuses, targets[0].visible().Status) + 1
		}
	case key >= '1' && key <= '4':
		b.status(int(key - '0'))
	case key == 'e' || k.Key() == tcell.KeyEnter:
		if r := l.selected(); r != nil {
			b.edit(r)
		}
	default:
		l.move(k.Key(), key, len(l.items()))
	}
}

func Run(client Client) error {
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return errors.New("An interactive terminal is required. Use tracker tui --print for a snapshot.")
	}
	screen, err := tcell.NewScreen()
	if err != nil {
		return err
	}
	if err = screen.Init(); err != nil {
		return err
	}
	defer screen.Fini()
	b := board{client: client, screen: screen, updates: make(chan func()), done: make(chan struct{})}
	defer close(b.done)
	events := make(chan tcell.Event)
	go screen.ChannelEvents(events, b.done)
	b.refresh()
	for !b.quitting || b.pending() > 0 || b.changing {
		if b.terminalErr != nil {
			return b.terminalErr
		}
		b.draw()
		select {
		case apply := <-b.updates:
			apply()
		case ev := <-events:
			switch e := ev.(type) {
			case *tcell.EventResize:
				screen.Sync()
			case *tcell.EventKey:
				b.key(e)
			case *tcell.EventError:
				return e
			case nil:
				return errors.New("Terminal closed.")
			}
		}
	}
	if len(b.recovery) > 0 {
		return fmt.Errorf("Unsynced drafts saved in %s", strings.Join(b.recovery, ", "))
	}
	return nil
}
