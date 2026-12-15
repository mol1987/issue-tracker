package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"issue-tracker/internal/tui"
)

type trackerClient struct {
	base, token string
	http        *http.Client
}

type apiError struct {
	Code    string `json:"error"`
	Message string `json:"message"`
}

func (e *apiError) Error() string { return e.Message }

var connectionError = errors.New("Cannot reach tracker. Check TRACKER_URL and that the server is running.")

var invalidResponse = errors.New("Invalid response from tracker.")

// Keep the original JSON for the CLI, including service errors.
func (c trackerClient) do(cmd command) ([]byte, error) {
	req, err := http.NewRequest(cmd.method, c.base+cmd.path, bytes.NewReader(cmd.body))
	if err != nil {
		return nil, errors.New("Invalid tracker URL.")
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if len(cmd.body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, connectionError
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || !json.Valid(data) {
		return nil, invalidResponse
	}
	if resp.StatusCode != http.StatusOK {
		var problem apiError
		if json.Unmarshal(data, &problem) != nil || problem.Message == "" {
			problem.Message = invalidResponse.Error()
		}
		return data, &problem
	}
	return data, nil
}

func (c trackerClient) request(cmd command, result any) error {
	data, err := c.do(cmd)
	if err != nil {
		return err
	}
	if json.Unmarshal(data, result) != nil {
		return invalidResponse
	}
	return nil
}

func (c trackerClient) Load() (tui.Sprint, error) {
	var sprint tui.Sprint
	err := c.request(command{method: "GET", path: "/sprints/active"}, &sprint)
	var problem *apiError
	if errors.As(err, &problem) && problem.Code == "no_active_sprint" {
		return tui.Sprint{}, nil
	}
	if err != nil {
		return tui.Sprint{}, err
	}
	if sprint.ID < 1 {
		return tui.Sprint{}, invalidResponse
	}
	// Fetch by ID so a sprint switch cannot mix one sprint's label with another's issues.
	sprint.Issues, err = c.Issues(sprint.ID)
	return sprint, err
}

func (c trackerClient) Issues(id int64) ([]tui.Issue, error) {
	var issues []tui.Issue
	path := "/issues"
	if id != 0 {
		path += fmt.Sprintf("?sprint=%d", id)
	}
	err := c.request(command{method: "GET", path: path}, &issues)
	return issues, err
}

func (c trackerClient) Add(sprintID int64, ids []int64) error {
	body, err := json.Marshal(map[string][]int64{"issue_ids": ids})
	if err != nil {
		return err
	}
	var result struct {
		SprintID int64 `json:"sprint_id"`
	}
	err = c.request(command{method: "POST", path: fmt.Sprintf("/sprints/active/issues?sprint_id=%d", sprintID), body: body}, &result)
	if err == nil && result.SprintID != sprintID {
		return errors.New("Sprint changed. Refresh to check membership.")
	}
	return err
}

func (c trackerClient) Sprints() ([]tui.Sprint, error) {
	var sprints []tui.Sprint
	err := c.request(command{method: "GET", path: "/sprints"}, &sprints)
	return sprints, err
}

func (c trackerClient) Start() (tui.Sprint, error) {
	var sprint tui.Sprint
	err := c.request(command{method: "POST", path: "/sprints"}, &sprint)
	if err == nil && (sprint.ID < 1 || sprint.EndedAt != nil) {
		return tui.Sprint{}, invalidResponse
	}
	return sprint, err
}

func (c trackerClient) End(id int64) (tui.Sprint, error) {
	var sprint tui.Sprint
	err := c.request(command{method: "POST", path: fmt.Sprintf("/sprints/active/end?sprint_id=%d", id)}, &sprint)
	if err == nil && (sprint.ID != id || sprint.EndedAt == nil) {
		return tui.Sprint{}, invalidResponse
	}
	return sprint, err
}

func (c trackerClient) Save(sprintID, id int64, change tui.Change) (tui.Issue, error) {
	var issue tui.Issue
	cmd := command{method: "PATCH", path: fmt.Sprintf("/issues/%d", id)}
	if id == 0 {
		cmd.method, cmd.path = "POST", "/issues"
		change.SprintID = sprintID
	}
	body, err := json.Marshal(change)
	if err != nil {
		return issue, err
	}
	if len(body) > 1<<20 {
		return issue, errors.New("Encoded request exceeds 1 MiB.")
	}
	cmd.body = body
	err = c.request(cmd, &issue)
	if err == nil && (issue.ID < 1 || (id != 0 && id != issue.ID) || issue.Status == "" || issue.Text == "") {
		err = invalidResponse
	}
	return issue, err
}
