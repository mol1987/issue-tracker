package tui

import (
	"fmt"
	"slices"
)

func (b *board) switchTab(next tab) {
	b.tab = next
	b.history.detail = nil
	switch next {
	case currentTab:
		b.refresh()
	case allTab:
		b.loadAll()
	case sprintsTab:
		b.loadSprints()
	}
}

// Both editable lists share row pointers, including their optimistic queues.
func (b *board) loadAll() {
	if b.all.loading || (b.all.loaded && b.pending() > 0) {
		return
	}
	b.all.loading = true
	rev := b.revision
	pending := b.pending() > 0
	go func() {
		issues, err := b.client.Issues(0)
		b.post(func() {
			b.all.loading = false
			if err != nil {
				b.message = err.Error()
				return
			}
			if pending || rev != b.revision {
				if b.all.loaded {
					return
				}
				// First visit during a save. Prefer local sprint rows, including
				// temporary issues which may not have a server ID yet.
				local := make(map[int64]bool)
				for _, r := range b.rows {
					local[r.confirmed.ID] = true
				}
				for _, i := range issues {
					if !local[i.ID] {
						b.all.rows = append(b.all.rows, &row{confirmed: i})
					}
				}
				b.all.rows = append(b.all.rows, b.rows...)
				b.all.loaded = true
				b.all.filter(nil)
				return
			}
			b.all.set(Sprint{Issues: issues}, b.rows)
			if b.query != "" {
				b.filter(b.selected())
			}
		})
	}()
}

func (b *board) addToSprint() {
	if b.sprint == 0 {
		b.message = "No active sprint · S to start"
		return
	}
	if b.adding != nil {
		b.message = "Adding issues…"
		return
	}
	members := make(map[int64]bool, len(b.rows))
	for _, r := range b.rows {
		members[r.confirmed.ID] = true
	}
	var ids []int64
	var rows []*row
	for _, r := range b.all.targets() {
		id := r.confirmed.ID
		if id == 0 {
			b.message = "Wait for the new issue to sync"
			return
		}
		if !members[id] {
			ids = append(ids, id)
			rows = append(rows, r)
		}
	}
	if len(ids) == 0 {
		b.message = "No new issues to add"
		return
	}
	b.revision++
	b.outstanding++
	b.adding = make(map[*row]bool, len(rows))
	for _, r := range rows {
		b.adding[r] = true
	}
	b.rows = append(b.rows, rows...)
	b.refilter()
	clear(b.all.marked)
	sprint := b.sprint
	go func() {
		err := b.client.Add(sprint, ids)
		b.post(func() {
			b.outstanding--
			if err != nil {
				b.quitting = false
				focus := b.selected()
				b.rows = slices.DeleteFunc(b.rows, func(r *row) bool {
					if b.adding[r] {
						delete(b.marked, r.confirmed.ID)
						return true
					}
					return false
				})
				b.filter(focus)
				b.message = err.Error()
			} else {
				b.message = fmt.Sprintf("Added %s to sprint #%d", issueCount(len(ids)), sprint)
			}
			b.adding = nil
		})
	}()
}
