package tui

import (
	"fmt"
	"slices"

	"github.com/gdamore/tcell/v2"
)

type navigation struct{ cursor, offset, page int }

func (n *navigation) move(code tcell.Key, key rune, count int) {
	switch {
	case key == 'j' || code == tcell.KeyDown:
		n.cursor++
	case key == 'k' || code == tcell.KeyUp:
		n.cursor--
	case key == 'g' || code == tcell.KeyHome:
		n.cursor = 0
	case key == 'G' || code == tcell.KeyEnd:
		n.cursor = count - 1
	case code == tcell.KeyPgDn:
		n.cursor += n.page
	case code == tcell.KeyPgUp:
		n.cursor -= n.page
	}
	n.cursor = max(0, min(n.cursor, count-1))
}

func (n *navigation) window(page, count int) (int, int) {
	n.page = page
	n.offset = max(0, min(n.offset, count-page, n.cursor), n.cursor-page+1)
	return n.offset, min(count, n.offset+page)
}

type sprintBrowser struct {
	navigation
	loaded, loading bool
	entries         []Sprint
	confirm         int64
	detail          *issueList
}

func (h *sprintBrowser) active() int64 {
	for _, s := range h.entries {
		if s.EndedAt == nil {
			return s.ID
		}
	}
	return 0
}

func (b *board) loadSprints() {
	h := &b.history
	if h.loading || b.changing {
		return
	}
	h.loading = true
	go func() {
		items, err := b.client.Sprints()
		b.post(func() {
			h.loading = false
			if err != nil {
				b.message = err.Error()
				return
			}
			var selected int64
			if len(h.entries) > 0 {
				selected = h.entries[h.cursor].ID
			}
			h.entries, h.loaded, h.cursor = items, true, 0
			for i, s := range items {
				if s.ID == selected {
					h.cursor = i
				}
			}
		})
	}()
}

// A separate list keeps the current sprint's selection and pending writes
// intact while browsing. Discard replies for a view the user has left.
func (b *board) openHistory(id int64) {
	detail := b.history.detail
	if detail == nil {
		detail = &issueList{sprint: id}
		b.history.detail = detail
	}
	if detail.loading {
		return
	}
	detail.loading = true
	go func() {
		issues, err := b.client.Issues(id)
		b.post(func() {
			if b.history.detail != detail {
				return
			}
			if err != nil {
				detail.loading = false
				if !detail.loaded {
					b.history.detail = nil
				}
				b.message = err.Error()
				return
			}
			detail.set(Sprint{ID: id, Issues: issues}, nil)
		})
	}()
}

// An ID of zero starts a sprint. A positive ID ends the confirmed sprint.
func (b *board) changeSprint(id int64) {
	h := &b.history
	if b.changing || h.loading {
		return
	}
	if b.pending() > 0 {
		b.message = "Wait for issue changes to sync first"
		return
	}
	b.changing = true
	b.revision++
	go func() {
		var s Sprint
		var err error
		if id == 0 {
			s, err = b.client.Start()
		} else {
			s, err = b.client.End(id)
		}
		b.post(func() {
			b.changing = false
			if err != nil {
				b.quitting = false
				b.message = err.Error()
				b.loadSprints()
				b.refresh()
				return
			}
			if id == 0 {
				b.issueList.set(s, nil)
				h.entries = slices.Insert(h.entries, 0, s)
				h.cursor = 0
				b.message = fmt.Sprintf("Started sprint #%d", s.ID)
			} else {
				b.issueList.set(Sprint{}, nil)
				h.entries[h.cursor] = s
				b.message = fmt.Sprintf("Ended sprint #%d", s.ID)
			}
			if b.tab == sprintsTab && !h.loaded {
				b.loadSprints()
			}
		})
	}()
}

func (b *board) sprintKey(code tcell.Key, key rune) {
	h := &b.history
	if d := h.detail; d != nil {
		switch {
		case code == tcell.KeyEscape || code == tcell.KeyBackspace2:
			h.detail = nil
		case key == 'r':
			b.openHistory(d.sprint)
		default:
			d.move(code, key, len(d.items()))
		}
		return
	}
	if code == tcell.KeyEscape {
		b.switchTab(currentTab)
		return
	}
	if key == 'r' {
		b.loadSprints()
		return
	}
	if b.changing {
		return
	}
	if h.loading || !h.loaded {
		h.move(code, key, len(h.entries))
		return
	}
	switch {
	case key == 'S' || key == 'n':
		if h.active() != 0 {
			b.message = "End the active sprint first"
			return
		}
		b.changeSprint(0)
	case len(h.entries) == 0:
		return
	case key == 'e' || key == 'E':
		s := h.entries[h.cursor]
		if s.EndedAt != nil {
			b.message = "This sprint has already ended"
			return
		}
		if b.pending() > 0 {
			b.message = "Wait for issue changes to sync first"
			return
		}
		h.confirm = s.ID
	case code == tcell.KeyEnter:
		s := h.entries[h.cursor]
		if s.EndedAt == nil {
			b.switchTab(currentTab)
		} else {
			b.openHistory(s.ID)
		}
	default:
		h.move(code, key, len(h.entries))
	}
}
