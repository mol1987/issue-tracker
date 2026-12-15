# Tracker

A Go CLI, terminal sprint board and small HTTP service backed by PostgreSQL. Issues have one text field, a status, a creator and an optional assignee. New issues start `open`.

## Start locally

Use Go 1.23+, Make and PostgreSQL with its server and client tools on your PATH. The examples use `jq`. When upgrading, stop the old server first. Its shared token no longer works on the new server. Earlier issues keep their data and show `null` for unknown users.

From the project directory, create a named account once and save the token in a secret manager for future sessions.

```sh
make build db-up
export TRACKER_TOKEN="$(./bin/tracker user create Alice | jq -er .token)"
./bin/tracker serve &
tracker_pid=$!
```

Wait for the listening message. Run `./bin/tracker user me` to check your identity and `./bin/tracker user list` to see the team.

## Save your client settings

The CLI and terminal board read `.env` from the directory where you run Tracker. Copy `.env.example` to `.env` and paste your personal token from `user create` or `user rotate`. If you followed the local setup above, the token is already in your shell's `TRACKER_TOKEN` variable.

```dotenv
TRACKER_TOKEN=your-personal-token
TRACKER_URL=http://127.0.0.1:8080
```

`TRACKER_URL` is optional and defaults to the local address shown above. Use HTTPS for a remote server. Exported variables override the corresponding file entries. Run `./bin/tracker user me` in a fresh shell to verify the file.

Keep `.env` private (`chmod 600 .env`). Git ignores it. Only run Tracker in directories you trust, since `TRACKER_URL` determines where your token is sent.

## Terminal sprint board

Run `./bin/tracker tui` with the same `TRACKER_TOKEN` and `TRACKER_URL` as the CLI. Use `./bin/tracker tui --print` for a plain-text snapshot with one row per issue, including its status, assignee and first line. When upgrading, restart the service with the rebuilt binary so it can check the sprint ID when creating issues or ending a sprint.

**Tab** cycles through **Current Sprint**, **All Issues** and **Sprints**. **Shift+Tab** goes back. All Issues includes backlog items and issues from past sprints, even when no sprint is active. A ◆ marks members of the current sprint. Sprints lists every sprint, newest first, with start and end dates in local time.

### Find and select issues

Press `/` and type to filter the list as you go. Search matches issue IDs, text, statuses, assignees and creators, ignoring case. Letters can have gaps. For example, `lgn alice` can find "Fix login" assigned to Alice. Use Enter to keep the filter, Esc to cancel typing or Ctrl+U to empty the search box. You can also search inside an ended sprint.

| Key | Action in Current Sprint or All Issues |
| --- | --- |
| Space | Toggle the focused issue. A ● marks a selected issue |
| Ctrl+A | Select all matching issues |
| Esc | Clear the filter first, then clear the selection |
| `s` or `1`–`4` | Change status for all selected issues |
| `m` | Add selected issues to the current sprint from All Issues |

Each tab keeps its own search and selection. Selections survive filtering, and the heading counts hidden selections. Status changes and sprint additions include all selected issues, even hidden ones. With no selection, they apply to the focused issue. Sprint additions skip existing members and succeed or fail together. Status changes sync individually, so a failed change rolls back only that issue.

### Sprints

| Key | Action |
| --- | --- |
| ↑ / ↓ or `k` / `j` | Select a sprint |
| Enter | Open the active board or browse an ended sprint's issues |
| Esc | Return from an ended sprint to the list |
| `e`, then `y` | End the selected active sprint. Press Esc to cancel |
| `n` or `S` | Start a new sprint when none is active |
| `r` | Refresh the displayed list |

Wait for pending edits to finish before ending a sprint. Ended sprints are read-only in the TUI. They retain their issue membership and show each issue's current text and status. Press Tab from history to return directly to the active board.

### Issues

| Key | Action |
| --- | --- |
| ↑ / ↓ or `k` / `j` | Select an issue and preview its text |
| `g` / `G`, Page Up / Down | Jump to the first or last issue, or move a page |
| Enter or `e` | Edit only the focused issue |
| `n` or `a` | Create a sprint issue in Current Sprint or a backlog issue in All Issues |
| `s` | Choose a status with the arrows and Enter, or cancel with Esc |
| `1` / `2` / `3` / `4` | Open and release / In progress and claim / Ready for review / Complete |
| `S` | Start a sprint when none is active |
| `r` | Refresh the sprint and see teammates' changes |
| `q` | Finish pending writes and quit |

Tracker uses `$VISUAL`, then `$EDITOR`, then `vi`. Choose an editor that waits until you close the file. For example, run `VISUAL="code --wait" ./bin/tracker tui`. The file contains just the issue text. Save to sync while the editor is open. The first nonblank save creates a new issue, and later saves update that issue. Close without saving to cancel. Closing does not undo earlier saves.

Changes appear immediately. An asterisk marks pending writes. If a write fails, the board rolls it back and displays the error. Tracker keeps unsynced text in a temporary file and prints its path on exit. After a connection failure, refresh before recreating a task in case the server accepted the first save.

## Users and assignments

Give each person or agent a separate account. Names are permanent, unique and case-sensitive. Each client sets its own `TRACKER_TOKEN`. All authenticated users can manage issues, assignments and sprints.

- `user create NAME`, `user rotate NAME` and `user revoke NAME` require direct database access. They use the local project database, PostgreSQL environment variables or `TRACKER_DATABASE_URL`, independently of `TRACKER_URL`.
- Create and rotate return the new token once in the JSON `token` field. PostgreSQL stores only the SHA-256 digest. Revocation disables access and preserves attribution. Rotation replaces the previous token and can reactivate an account.
- The server sets `created_by` from the creator's token. Setting `worked_on` claims an unassigned issue. If another user owns it, the command returns `already_assigned`. Review and completion keep the assignee. Setting `open` clears the assignment.
- `issue assign ID NAME` explicitly hands off an issue without changing its status. `issue unassign ID` releases it and returns a `worked_on` issue to `open`. Use `issue list --created-by Alice --assignee Bob` to filter by both names.

## Work through a sprint

```sh
id=$(./bin/tracker issue create "Fix the empty results page" | jq -r .id)
sprint=$(./bin/tracker sprint start | jq -r .id)
./bin/tracker sprint add "$id"
./bin/tracker issue status "$id" worked_on
printf 'Fix empty results.\nInclude a regression test.' | ./bin/tracker issue edit "$id" -
./bin/tracker issue status "$id" ready_for_review
./bin/tracker issue list --sprint active --status ready_for_review
./bin/tracker issue status "$id" complete
./bin/tracker sprint end
./bin/tracker issue list --sprint "$sprint"
```

One sprint can be active at a time. `sprint add` accepts multiple IDs, ignores existing memberships and applies the whole batch atomically. Ending a sprint keeps its membership and leaves statuses unchanged. Historical lists show the current text and status of each member.

Use `-` for text to read stdin verbatim. Requests can contain up to 1 MiB of JSON. Data commands print a JSON object or array on stdout. Errors print JSON with `error` and `message` on stderr. Exit codes are 0 for success, 1 for service or I/O errors and 2 for usage or configuration errors. Run `./bin/tracker --help` for all commands.

## Operations

- Stop the background service with `kill "$tracker_pid"`, then run `make db-down`. Data stays in `.postgres/`.
- `make serve` builds and runs the service in the foreground with the local database. Only clients need `TRACKER_TOKEN`. `make test` runs SQL and Go tests using temporary tables.
- `make db-up` also upgrades the original schema. It joins title and nonempty description with a blank line and maps `in_progress` to `worked_on` and `closed` to `complete`.
- For a separate PostgreSQL database, apply `db/schema.sql` first, set `TRACKER_DATABASE_URL` on the service and run `./bin/tracker serve`. The service listens on `127.0.0.1:8080` by default. Override with `TRACKER_ADDR`. For remote clients, put the service behind HTTPS and set `TRACKER_URL` on the client.
