package tui

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/uniseg"
)

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

func title(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return clean(line)
}

func issueCount(n int) string {
	if n == 1 {
		return "1 issue"
	}
	return fmt.Sprintf("%d issues", n)
}

func Print(out io.Writer, s Sprint) error {
	if s.ID == 0 {
		_, err := fmt.Fprintln(out, "No active sprint.")
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "Sprint #%d · %s\n", s.ID, issueCount(len(s.Issues)))
	fmt.Fprintln(w, "ID\tSTATUS\tASSIGNEE\tISSUE")
	for _, i := range s.Issues {
		fmt.Fprintf(w, "#%d\t%s\t%s\t%s\n", i.ID, clean(i.Status), name(i.Assignee), title(i.Text))
	}
	return w.Flush()
}

func name(s string) string {
	if s == "" {
		return "—"
	}
	return clean(s)
}

var (
	plain     = tcell.StyleDefault
	accent    = plain.Foreground(tcell.ColorAqua).Bold(true)
	muted     = plain.Foreground(tcell.ColorGray)
	warn      = plain.Foreground(tcell.ColorYellow)
	highlight = plain.Background(tcell.ColorNavy).Foreground(tcell.ColorWhite)
)

func badge(status string) (string, tcell.Style) {
	switch status {
	case "open":
		return "○ Open", plain
	case "worked_on":
		return "◐ In progress", plain.Foreground(tcell.ColorAqua)
	case "ready_for_review":
		return "◇ Review", warn
	case "complete":
		return "✓ Complete", plain.Foreground(tcell.ColorLime)
	}
	return clean(status), plain
}

// put clips at cell boundaries, preserving wide glyphs and combining marks.
func (b *board) put(x, y, width int, style tcell.Style, text string) int {
	g := uniseg.NewGraphemes(text)
	for g.Next() {
		size := g.Width()
		if size == 0 {
			continue
		}
		if size > width {
			break
		}
		r := g.Runes()
		b.screen.SetContent(x, y, r[0], r[1:], style)
		x += size
		width -= size
	}
	return x
}

func (b *board) fill(x, y, w int, s tcell.Style) {
	for n := 0; n < w; n++ {
		b.screen.SetContent(x+n, y, ' ', nil, s)
	}
}

func (b *board) frame(x, y, w, h int, label string, s tcell.Style) {
	line := strings.Repeat("─", w-2)
	b.put(x, y, w, s, "╭"+line+"╮")
	b.put(x, y+h-1, w, s, "╰"+line+"╯")
	for n := 1; n < h-1; n++ {
		b.screen.SetContent(x, y+n, '│', nil, s)
		b.screen.SetContent(x+w-1, y+n, '│', nil, s)
	}
	b.put(x+2, y, w-4, s, " "+label+" ")
}

func (b *board) draw() {
	w, h := b.screen.Size()
	b.screen.Clear()
	defer b.screen.Show()
	if w < 36 || h < 10 {
		b.put(0, 0, w, warn, "Resize to 36 × 10 or larger")
		return
	}
	b.tabs(w)
	history := &b.history
	l := b.listView()
	var keys []string
	var info string
	if l == nil {
		info, keys = b.sprintList(w, h)
	} else {
		b.drawIssues(l, w, h)
		info, keys = b.issueHints(l, w)
	}
	if b.changing {
		info = "Updating sprint…"
	}
	if pending := b.pending(); pending > 0 {
		info = fmt.Sprintf("Saving %d…", pending)
	}
	style := muted
	if b.message != "" {
		info, style = clean(b.message), warn
	}
	if len(b.recovery) > 0 {
		info, style = "Draft path on quit · "+info, warn
	}
	if history.confirm != 0 {
		info, style = fmt.Sprintf("End sprint #%d?", history.confirm), warn.Bold(true)
		keys = []string{"y", "end sprint", "Esc", "cancel"}
	}
	if l != nil && l.searching {
		info, style = "/ "+clean(l.query)+"▏", accent
		keys = []string{"↵", "apply", "Esc", "cancel", "↑↓", "move"}
	}
	b.put(1, h-2, w-2, style, info)
	if b.picker > 0 {
		b.menu(w, h)
		keys = []string{"↑↓", "move", "↵", "set", "Esc", "cancel"}
	}
	x := 1
	for n, str := range keys {
		if n%2 == 0 && x+uniseg.StringWidth(str)+1+uniseg.StringWidth(keys[n+1]) > w {
			break
		}
		style := accent
		if n%2 == 1 {
			style = plain
		}
		x = b.put(x, h-1, w-x, style, str) + 1 + n%2
	}
}

func (b *board) tabs(w int) {
	x := 1
	if w >= 60 {
		x = b.put(x, 0, 9, accent, " TRACKER ") + 2
	}
	labels := []string{" Current Sprint ", " All Issues ", " Sprints "}
	if w < 47 {
		labels = []string{"Current", "All Issues", "Sprints"}
	}
	for n, label := range labels {
		style := plain
		if b.tab == tab(n) {
			style = accent.Reverse(true)
		}
		x = b.put(x, 0, w-x, style, label) + 1
	}
	b.put(x, 0, 5, muted, "[Tab]")
}

func (b *board) issueHints(l *issueList, w int) (string, []string) {
	info := "Synced"
	keys := []string{"/", "find", "Space", "select", "s", "status"}
	if b.tab == allTab {
		info = "No active sprint"
		if b.sprint != 0 {
			info = fmt.Sprintf("◆ In sprint #%d", b.sprint)
		}
		keys = append(keys, "m", "to sprint")
	}
	keys = append(keys, "↵", "edit", "n", "new", "r", "refresh", "q", "quit", "Ctrl+A", "select all")
	if w < 54 {
		keys = []string{"/", "find", "Space", "mark", "s", "set"}
		if b.tab == allTab {
			keys = append(keys, "m", "add")
		}
		keys = append(keys, "n", "new", "q", "quit")
	}
	if b.tab == currentTab && l.sprint == 0 {
		keys = []string{"r", "refresh", "q", "quit"}
		if l.loaded {
			keys = append([]string{"S", "start sprint"}, keys...)
		}
	}
	if l == b.history.detail {
		info = "Read-only · Current statuses"
		keys = []string{"Esc", "back", "/", "find", "r", "refresh", "q", "quit"}
	}
	if len(l.marked) > 0 {
		keys = []string{"s", "status"}
		if b.tab == allTab {
			keys = append(keys, "m", "to sprint")
		}
		keys = append(keys, "Esc", "clear", "Space", "toggle", "Ctrl+A", "select all", "/", "find")
	}
	if l.query != "" {
		info = "/ " + clean(l.query) + " · Esc clear"
	}
	if !l.loaded {
		info = "r retry"
	}
	if l.loading {
		info = "Loading issues…"
	}
	return info, keys
}

func (b *board) drawIssues(l *issueList, w, h int) {
	done := 0
	for _, r := range l.rows {
		if r.visible().Status == "complete" {
			done++
		}
	}
	if total := len(l.rows); total > 0 && w >= 75 {
		count := fmt.Sprintf("%d/%d done", done, total)
		x := w - len(count) - 1
		b.put(x, 0, len(count), plain, count)
		if x > 72 {
			filled := 12 * done / total
			b.put(x-14, 0, 12, plain.Foreground(tcell.ColorLime), strings.Repeat("━", filled))
			b.put(x-14+filled, 0, 12, muted, strings.Repeat("─", 12-filled))
		}
	}
	listW, listH := w, h-3
	if w >= 104 {
		listW = w * 56 / 100
		b.preview(l, listW, 1, w-listW, h-3)
	} else if h >= 19 {
		listH = (h - 3) * 3 / 5
		b.preview(l, 0, 1+listH, w, h-3-listH)
	}
	b.list(l, listW, listH)
}

func (b *board) list(l *issueList, w, h int) {
	items := l.items()
	heading := "Issues"
	if b.tab == allTab {
		heading = issueCount(len(l.rows))
	}
	if l.sprint != 0 {
		heading = fmt.Sprintf("Sprint #%d · %s", l.sprint, issueCount(len(l.rows)))
		if l == b.history.detail {
			heading += " · Ended"
		}
	}
	if l.query != "" || l.searching {
		heading = fmt.Sprintf("%d/%d matches", len(items), len(l.rows))
	}
	if selected := l.selectionLabel(); selected != "" {
		if uniseg.StringWidth(heading+selected)+9 > w {
			heading = selected
		} else {
			heading += " · " + selected
		}
	}
	b.frame(0, 1, w, h, heading, accent)
	if len(items) == 0 {
		label := "Loading issues…"
		switch {
		case !l.loaded && !l.loading:
			label = "Unable to load issues · r retry"
		case l.query != "" && l.loaded:
			label = "No matches · Esc to clear"
		case b.tab == allTab && l.loaded:
			label = "No issues yet · n to add one"
		case l.loaded && l.sprint == 0:
			label = "No active sprint · S to start"
		case l == b.history.detail && l.loaded:
			label = "No issues in this sprint"
		case l.sprint != 0 && l.loaded:
			label = "No issues yet · n to add one"
		}
		b.put(3, 3, w-6, plain, label)
		return
	}
	members := make(map[*row]bool)
	if b.tab == allTab {
		for _, r := range b.rows {
			members[r] = true
		}
	}
	first, last := l.window(h-2, len(items))
	for n := first; n < last; n++ {
		r := items[n]
		i := r.visible()
		y := 2 + n - l.offset
		textStyle, idStyle := plain, muted
		label, statusStyle := badge(i.Status)
		if n == l.cursor {
			b.fill(1, y, w-2, highlight)
			textStyle, idStyle = highlight.Bold(true), highlight
			statusStyle = statusStyle.Background(tcell.ColorNavy).Bold(true)
			b.put(1, y, 1, highlight, "›")
		}
		if l.marked[i.ID] {
			b.put(1, y, 1, idStyle.Foreground(tcell.ColorAqua).Bold(true), "●")
		}
		if members[r] {
			b.put(16, y, 1, idStyle.Foreground(tcell.ColorLime), "◆")
		}
		id := fmt.Sprintf("#%d", i.ID)
		if i.ID == 0 {
			id = "new"
		}
		if len(r.queue) > 0 || b.adding[r] {
			id += "*"
			idStyle = idStyle.Foreground(tcell.ColorYellow)
		}
		b.put(3, y, 14, statusStyle, label)
		x := b.put(18, y, w-20, idStyle, id)
		x = max(x+1, 25)
		b.put(x, y, w-x-2, textStyle, title(i.Text))
	}
	pos := fmt.Sprintf(" %d/%d ", l.cursor+1, len(items))
	b.put(w-len(pos)-2, h, len(pos), accent, pos)
}

func (b *board) preview(l *issueList, x, y, w, h int) {
	r := l.selected()
	if r == nil {
		b.frame(x, y, w, h, "Preview", muted)
		return
	}
	i := r.visible()
	label := fmt.Sprintf("Issue #%d", i.ID)
	if i.ID == 0 {
		label = "New issue"
	}
	b.frame(x, y, w, h, label, muted)
	label, style := badge(i.Status)
	left := x + 2
	next := b.put(left, y+1, w-4, style, label)
	b.put(next+2, y+1, x+w-next-4, plain, "→ "+name(i.Assignee))
	b.put(left, y+2, w-4, muted, "Created by "+name(i.CreatedBy))
	// Limit work to the visible portion even for a single very long line.
	limit := (w - 4) * (h - 4) * 4
	text := i.Text[:min(len(i.Text), limit)]
	col, line := 0, y+4
	for _, part := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		g := uniseg.NewGraphemes(clean(part))
		for g.Next() {
			if col+g.Width() > w-4 {
				col = 0
				line++
			}
			if line >= y+h-1 {
				return
			}
			if g.Width() == 0 {
				continue
			}
			rs := g.Runes()
			b.screen.SetContent(left+col, line, rs[0], rs[1:], plain)
			col += g.Width()
		}
		line++
		col = 0
		if line >= y+h-1 {
			return
		}
	}
}

func (b *board) menu(w, h int) {
	width := min(43, w-2)
	x, y := (w-width)/2, (h-6)/2
	for n := 0; n < 6; n++ {
		b.fill(x, y+n, width, plain)
	}
	heading := "Set status"
	if n := len(b.listView().marked); n > 0 {
		heading += " · " + issueCount(n)
	}
	b.frame(x, y, width, 6, heading, accent)
	for n, status := range statuses {
		label, style := badge(status)
		if b.picker == n+1 {
			b.fill(x+1, y+n+1, width-2, highlight)
			style = highlight.Bold(true)
		}
		b.put(x+2, y+n+1, width-4, style, fmt.Sprintf("%d  %s", n+1, label))
		if n < 2 {
			b.put(x+20, y+n+1, width-22, style, []string{"release", "claim"}[n])
		}
	}
}

func (b *board) sprintList(w, h int) (string, []string) {
	v := &b.history
	b.frame(0, 1, w, h-3, fmt.Sprintf("Sprints · %d", len(v.entries)), accent)
	keys := []string{"r", "refresh", "q", "quit"}
	if w < 42 {
		keys = []string{"q", "quit"}
	}
	if !v.loaded {
		if v.loading {
			return "Loading sprints…", keys
		}
		return "Unable to load sprints · r retry", keys
	}
	info := "No active sprint"
	if id := v.active(); id != 0 {
		info = fmt.Sprintf("Active sprint #%d", id)
		if v.entries[v.cursor].ID == id {
			keys = append([]string{"e", "end sprint"}, keys...)
		}
	} else {
		keys = append([]string{"n", "new sprint"}, keys...)
	}
	if v.loading {
		info = "Refreshing sprints…"
	}
	if len(v.entries) == 0 {
		b.put(3, 3, w-6, plain, "No sprints yet · n to start")
		return info, keys
	}
	if w >= 56 {
		keys = append([]string{"↑↓", "move", "Enter", "view"}, keys...)
	} else {
		keys = append([]string{"↵", "view"}, keys...)
	}
	date := "02 Jan 2006 15:04"
	start, end := 27, 49
	if w < 68 {
		date = "2006-01-02"
		start, end = 22, 35
	}
	if w < 47 {
		date = "02 Jan"
		start, end = 18, 26
	}
	b.put(3, 2, 8, muted, "SPRINT")
	b.put(11, 2, 7, muted, "STATE")
	b.put(start, 2, 7, muted, "STARTED")
	b.put(end, 2, 7, muted, "ENDED")
	first, last := v.window(h-6, len(v.entries))
	for n := first; n < last; n++ {
		s := v.entries[n]
		y := 3 + n - first
		state, ended := "Active", "—"
		style, stateStyle := plain, plain.Foreground(tcell.ColorLime)
		if s.EndedAt != nil {
			state, ended, stateStyle = "Ended", s.EndedAt.Local().Format(date), muted
		}
		if n == v.cursor {
			b.fill(1, y, w-2, highlight)
			b.put(1, y, 1, highlight, "›")
			style = highlight.Bold(true)
			stateStyle = stateStyle.Background(tcell.ColorNavy).Bold(true)
		}
		b.put(3, y, 7, style, fmt.Sprintf("#%d", s.ID))
		b.put(11, y, 6, stateStyle, state)
		b.put(start, y, end-start-1, style, s.StartedAt.Local().Format(date))
		b.put(end, y, w-end-2, style, ended)
	}
	return info, keys
}
