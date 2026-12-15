package tui

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
)

// A smaller score ranks higher. Prefer contiguous matches and word prefixes,
// then subsequences with fewer gaps. Each term must match in a single field.
func score(field, term string) int {
	if pos := strings.Index(field, term); pos >= 0 {
		if pos == 0 {
			return 0
		}
		if strings.ContainsRune(" _-/\n", rune(field[pos-1])) {
			return 1
		}
		return 2
	}
	start := -1
	remaining := term
	for pos, r := range field {
		want, n := utf8.DecodeRuneInString(remaining)
		if r != want {
			continue
		}
		if start < 0 {
			start = pos
		}
		remaining = remaining[n:]
		if remaining == "" {
			return 3 + pos + utf8.RuneLen(r) - start - len(term)
		}
	}
	return -1
}

func (r *row) searchScore(terms []string) int {
	i := r.visible()
	if r.searchSource != i || r.fields == nil {
		label, _ := badge(i.Status)
		r.searchSource = i
		r.fields = []string{fmt.Sprintf("#%d", i.ID), strings.ToLower(i.Text), strings.ToLower(i.Assignee), strings.ToLower(i.CreatedBy), i.Status, strings.ToLower(label)}
	}
	total := 0
	for _, term := range terms {
		best := -1
		for _, field := range r.fields {
			if n := score(field, term); n >= 0 && (best < 0 || n < best) {
				best = n
			}
			if best == 0 {
				break
			}
		}
		if best < 0 {
			return -1
		}
		total += best
	}
	return total
}

func (l *issueList) items() []*row {
	if l.query == "" {
		return l.rows
	}
	return l.matches
}

// Keep the cursor on the same issue across refreshes and edits. When typing
// a query, pass nil to focus the best match instead.
func (l *issueList) filter(focus *row) {
	l.matches = nil
	if l.query != "" {
		terms := strings.Fields(strings.ToLower(l.query))
		type match struct {
			r     *row
			score int
		}
		var ranked []match
		for _, r := range l.rows {
			if n := r.searchScore(terms); n >= 0 {
				ranked = append(ranked, match{r, n})
			}
		}
		slices.SortStableFunc(ranked, func(a, b match) int { return a.score - b.score })
		for _, m := range ranked {
			l.matches = append(l.matches, m.r)
		}
	}
	l.cursor = max(0, min(l.cursor, len(l.items())-1))
	if focus == nil {
		l.cursor, l.offset = 0, 0
	} else if n := slices.Index(l.items(), focus); n >= 0 {
		l.cursor = n
	}
}

func (l *issueList) searchKey(code tcell.Key, key rune) {
	switch code {
	case tcell.KeyEnter:
		l.searching = false
		return
	case tcell.KeyEscape, tcell.KeyCtrlC:
		l.searching = false
		l.query = l.previous
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		_, size := utf8.DecodeLastRuneInString(l.query)
		l.query = l.query[:len(l.query)-size]
	case tcell.KeyCtrlU:
		l.query = ""
	case tcell.KeyRune:
		l.query += string(key)
	default:
		l.move(code, key, len(l.items()))
		return
	}
	l.filter(nil)
}

func (l *issueList) selectRows(all bool) {
	if l.marked == nil {
		l.marked = make(map[int64]bool)
	}
	if all {
		for _, r := range l.items() {
			if id := r.confirmed.ID; id > 0 {
				l.marked[id] = true
			}
		}
	} else if r := l.selected(); r != nil {
		id := r.confirmed.ID
		if l.marked[id] {
			delete(l.marked, id)
		} else if id > 0 {
			l.marked[id] = true
		}
	}
}

func (l *issueList) targets() []*row {
	if len(l.marked) == 0 {
		if r := l.selected(); r != nil {
			return []*row{r}
		}
		return nil
	}
	var targets []*row
	for _, r := range l.rows {
		if l.marked[r.confirmed.ID] {
			targets = append(targets, r)
		}
	}
	return targets
}

func (l *issueList) selectionLabel() string {
	if len(l.marked) == 0 {
		return ""
	}
	label := fmt.Sprintf("%d selected", len(l.marked))
	if l.query != "" {
		hidden := len(l.marked)
		for _, r := range l.matches {
			if l.marked[r.confirmed.ID] {
				hidden--
			}
		}
		if hidden > 0 {
			label += fmt.Sprintf(" (%d hidden)", hidden)
		}
	}
	return label
}
