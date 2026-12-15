package tui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/shlex"
)

type editSession struct {
	path, last              string
	row                     *row
	pending                 int
	closed, failed, invalid bool
}

func (b *board) finishFile(e *editSession) {
	if !e.closed || e.pending != 0 {
		return
	}
	if e.invalid || e.failed {
		b.recovery = append(b.recovery, e.path)
	} else {
		os.Remove(e.path)
	}
}

func editorCommand() ([]string, error) {
	for _, name := range []string{"VISUAL", "EDITOR"} {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			parts, err := shlex.Split(value)
			if err != nil || len(parts) == 0 {
				return nil, fmt.Errorf("Invalid %s command", name)
			}
			return parts, nil
		}
	}
	return []string{"vi"}, nil
}

func readDraft(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil {
		return "", err
	}
	if len(data) > 1<<20 {
		return "", errors.New("Draft exceeds 1 MiB")
	}
	if !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
		return "", errors.New("Expected UTF-8 text without NUL bytes")
	}
	return string(data), nil
}

func (b *board) saveFile(e *editSession) {
	text, err := readDraft(e.path)
	e.invalid = err != nil
	if err != nil {
		b.message = err.Error()
		return
	}
	if text == e.last || strings.TrimSpace(text) == "" {
		return
	}
	e.last = text
	if e.row == nil {
		e.row = &row{confirmed: Issue{Status: "open"}}
		l := b.listView()
		l.query = ""
		if b.tab == currentTab {
			e.row.createSprint = b.sprint
			b.rows = append(b.rows, e.row)
		}
		if b.all.loaded {
			b.all.rows = append(b.all.rows, e.row)
		}
		l.filter(e.row)
	} else if e.row.confirmed.ID == 0 && len(e.row.queue) == 0 {
		e.failed = true
		return // Preserve the draft after a rejected or ambiguous create.
	}
	b.enqueue(e.row, write{Change: Change{Text: text}, editor: e})
	b.refilter()
}

func (b *board) edit(r *row) {
	argv, err := editorCommand()
	if err != nil {
		b.message = err.Error()
		return
	}
	e := &editSession{row: r}
	if r != nil {
		e.last = r.visible().Text
	}
	f, err := os.CreateTemp("", "tracker-*.md")
	if err != nil {
		b.message = err.Error()
		return
	}
	e.path = f.Name()
	defer func() { e.closed = true; b.finishFile(e) }()
	_, err = f.WriteString(e.last)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		b.message = err.Error()
		return
	}

	cmd := exec.Command(argv[0], append(argv[1:], e.path)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err = b.screen.Suspend(); err != nil {
		b.message = err.Error()
		return
	}
	defer func() {
		if err := b.screen.Resume(); err != nil {
			b.terminalErr = err
		}
	}()
	if err = cmd.Start(); err != nil {
		b.message = err.Error()
		return
	}
	b.revision++ // Invalidate a refresh that still references the pre-edit rows.
	exit := make(chan error, 1)
	go func() { exit <- cmd.Wait() }()

	// Observe the path, not an open descriptor. Many editors replace the file
	// on save. Let writes settle for one tick and always read once on exit.
	ticker := time.NewTicker(120 * time.Millisecond)
	defer ticker.Stop()
	var previous os.FileInfo
	dirty := false
	for {
		select {
		case apply := <-b.updates:
			apply()
		case <-ticker.C:
			info, err := os.Stat(e.path)
			if err != nil {
				continue
			}
			if previous == nil || !os.SameFile(previous, info) || previous.Size() != info.Size() || !previous.ModTime().Equal(info.ModTime()) {
				previous, dirty = info, true
			} else if dirty {
				b.saveFile(e)
				dirty = false
			}
		case err := <-exit:
			if err != nil {
				b.message = "Editor · " + err.Error()
				text, readErr := readDraft(e.path)
				e.invalid = readErr != nil || text != e.last
			} else {
				b.saveFile(e)
			}
			return
		}
	}
}
