package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

const usage = `Usage
  tracker tui [--print]         (interactive sprint board or plain-text snapshot)
  tracker user create NAME      (database access, returns a personal token once)
  tracker user rotate NAME      (database access, replaces the token)
  tracker user revoke NAME      (database access, disables the token)
  tracker user me
  tracker user list
  tracker issue create TEXT
  tracker issue get ID
  tracker issue edit ID TEXT
  tracker issue status ID STATUS
  tracker issue assign ID NAME
  tracker issue unassign ID
  tracker issue list [--status STATUS] [--sprint active|ID] [--assignee NAME] [--created-by NAME]
  tracker sprint start
  tracker sprint current
  tracker sprint add ISSUE_ID [ISSUE_ID ...]
  tracker sprint end
  tracker sprint list
  tracker serve

New issues start open. Valid statuses are open, worked_on, ready_for_review and complete.
Use - for TEXT to read stdin. Sprint add and end target the active sprint.
Set worked_on to claim an issue. Reopening releases it. Review and completion keep its assignee.
Set TRACKER_TOKEN and optionally TRACKER_URL in .env in the current directory.
Environment variables take precedence. The default service is http://127.0.0.1:8080.
Administration and serve use TRACKER_DATABASE_URL or the project's local PostgreSQL database.
Except for tui, results are JSON on stdout. Errors are JSON on stderr. Exit codes are 0 for success,
1 for service or I/O errors and 2 for usage or configuration errors.
`

type command struct {
	method, path string
	body         []byte
}

var badUsage = errors.New("Invalid command or arguments. Run tracker --help for usage.")

func issueID(s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id < 1 {
		return 0, errors.New("Issue IDs must be positive integers.")
	}
	return id, nil
}

func parse(args []string, stdin io.Reader) (command, error) {
	if len(args) < 2 {
		return command{}, badUsage
	}
	rest := args[2:]
	switch args[0] + " " + args[1] {
	case "user me", "user list":
		if len(rest) != 0 {
			return command{}, badUsage
		}
		if args[1] == "me" {
			return command{method: "GET", path: "/users/me"}, nil
		}
		return command{method: "GET", path: "/users"}, nil
	case "issue list":
		flags := flag.NewFlagSet("issue list", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		flags.String("status", "", "")
		flags.String("sprint", "", "")
		flags.String("assignee", "", "")
		flags.String("created-by", "", "")
		if flags.Parse(rest) != nil || flags.NArg() != 0 {
			return command{}, badUsage
		}
		q := url.Values{}
		flags.Visit(func(f *flag.Flag) { q.Set(strings.ReplaceAll(f.Name, "-", "_"), f.Value.String()) })
		path := "/issues"
		if len(q) > 0 {
			path += "?" + q.Encode()
		}
		return command{method: "GET", path: path}, nil
	case "issue create":
		if len(rest) == 1 {
			return textCommand("POST", "/issues", rest[0], stdin)
		}
	case "issue get", "issue edit", "issue status", "issue assign", "issue unassign":
		if len(rest) < 1 {
			return command{}, badUsage
		}
		id, err := issueID(rest[0])
		if err != nil {
			return command{}, err
		}
		path := fmt.Sprintf("/issues/%d", id)
		switch {
		case args[1] == "get" && len(rest) == 1:
			return command{method: "GET", path: path}, nil
		case args[1] == "edit" && len(rest) == 2:
			return textCommand("PATCH", path, rest[1], stdin)
		case args[1] == "assign" && len(rest) == 2:
			body, err := json.Marshal(map[string]string{"name": rest[1]})
			return command{"PUT", path + "/assignee", body}, err
		case args[1] == "unassign" && len(rest) == 1:
			return command{method: "DELETE", path: path + "/assignee"}, nil
		case args[1] == "status" && len(rest) == 2:
			body, err := json.Marshal(map[string]string{"status": rest[1]})
			return command{"PATCH", path, body}, err
		}
	case "sprint add":
		if len(rest) == 0 {
			return command{}, badUsage
		}
		ids := make([]int64, 0, len(rest))
		for _, s := range rest {
			id, err := issueID(s)
			if err != nil {
				return command{}, err
			}
			ids = append(ids, id)
		}
		body, err := json.Marshal(map[string][]int64{"issue_ids": ids})
		return command{"POST", "/sprints/active/issues", body}, err
	case "sprint start", "sprint end", "sprint list", "sprint current":
		if len(rest) != 0 {
			return command{}, badUsage
		}
		return map[string]command{
			"start":   {method: "POST", path: "/sprints"},
			"end":     {method: "POST", path: "/sprints/active/end"},
			"list":    {method: "GET", path: "/sprints"},
			"current": {method: "GET", path: "/sprints/active"},
		}[args[1]], nil
	}
	return command{}, badUsage
}

func textCommand(method, path, text string, stdin io.Reader) (command, error) {
	if text == "-" {
		data, err := io.ReadAll(io.LimitReader(stdin, 1<<20))
		if err != nil {
			return command{}, errors.New("Cannot read issue text from stdin.")
		}
		text = string(data)
	}
	if !utf8.ValidString(text) || strings.TrimSpace(text) == "" {
		return command{}, errors.New("Issue text must be nonblank UTF-8.")
	}
	body, err := json.Marshal(map[string]string{"text": text})
	if len(body) > 1<<20 {
		return command{}, errors.New("Encoded request exceeds 1 MiB.")
	}
	return command{method, path, body}, err
}
