package jira

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// EngineerSubtaskType is the Jira issue type name of the engineer sub-tasks that
// decide whether a Story can be moved to the testing phase.
const EngineerSubtaskType = "Sub-task Engineer"

// isQASubtaskType reports whether a sub-task issue type is a QA sub-task. Jira
// projects spell it differently ("Sub-task QA", "subtask QA", "Subtask-QA", ...),
// so the name is compared case-insensitively with spaces and dashes ignored.
func isQASubtaskType(name string) bool {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if r != ' ' && r != '-' && r != '_' {
			b.WriteRune(r)
		}
	}
	return b.String() == "subtaskqa"
}

// StoryCandidate is a Story that qualifies for an automatic status change.
type StoryCandidate struct {
	Key              string
	Summary          string
	Status           string
	Project          string
	URL              string
	Target           string // status the Story should move to
	Reason           string // why it qualifies, for logs & report
	TotalSubtasks    int
	EngineerSubtasks int
	QASubtasks       int
}

// StoryFilter limits which Stories are checked for auto-transition.
type StoryFilter struct {
	Projects     []string // Jira project keys or names
	StartDate    string   // YYYY-MM-DD, inclusive; empty = no lower bound (on "created")
	EndDate      string   // YYYY-MM-DD, inclusive; empty = no upper bound (on "created")
	ReadyStatus  string   // target when all Sub-task Engineer are done (e.g. "Ready to Test")
	DoneStatus   string   // target when ALL sub-tasks are done (e.g. "Done")
	SkipStatuses []string // Story statuses never moved to ReadyStatus (e.g. already in QA)
}

// storySearchResponse mirrors the Jira search API response for Stories, including
// the embedded "subtasks" field (each child carries its own type and status).
type storySearchResponse struct {
	Issues []struct {
		Key    string `json:"key"`
		Fields struct {
			Summary string `json:"summary"`
			Status  struct {
				Name string `json:"name"`
			} `json:"status"`
			Project struct {
				Key string `json:"key"`
			} `json:"project"`
			Subtasks []struct {
				Key    string `json:"key"`
				Fields struct {
					Status struct {
						Name           string `json:"name"`
						StatusCategory struct {
							Key string `json:"key"`
						} `json:"statusCategory"`
					} `json:"status"`
					IssueType struct {
						Name string `json:"name"`
					} `json:"issuetype"`
				} `json:"fields"`
			} `json:"subtasks"`
		} `json:"fields"`
	} `json:"issues"`
	NextPageToken string `json:"nextPageToken"`
	IsLast        bool   `json:"isLast"`
}

// GetStoriesToTransition returns Stories in the given projects/date range that
// should change status, with the target decided by classifyStory:
//  1. ALL sub-tasks (any type) done AND at least one Sub-task QA exists
//     → f.DoneStatus (a Story without a QA sub-task is never moved to Done)
//  2. ALL Sub-task Engineer done (others not)  → f.ReadyStatus, unless the Story
//     is already in f.SkipStatuses
//
// Stories already in their target status are left out.
func (c *Client) GetStoriesToTransition(f StoryFilter) ([]StoryCandidate, error) {
	if len(f.Projects) == 0 {
		return nil, fmt.Errorf("no project configured")
	}

	clauses := []string{
		fmt.Sprintf("project in (%s)", quoteJQLList(f.Projects)),
		"issuetype = Story",
		"statusCategory != Done",
	}
	if f.StartDate != "" {
		clauses = append(clauses, fmt.Sprintf(`created >= "%s"`, strings.ReplaceAll(f.StartDate, "-", "/")))
	}
	if f.EndDate != "" {
		// "created <= date" stops at 00:00 of that day, so use "< date + 1d" to keep it inclusive.
		clauses = append(clauses, fmt.Sprintf(`created < "%s"`, nextDay(f.EndDate)))
	}
	jql := strings.Join(clauses, " AND ") + " ORDER BY created ASC"

	var candidates []StoryCandidate
	pageToken := ""
	for {
		page, err := c.searchStories(jql, pageToken)
		if err != nil {
			return nil, err
		}
		for _, raw := range page.Issues {
			subs := make([]subtaskState, 0, len(raw.Fields.Subtasks))
			for _, st := range raw.Fields.Subtasks {
				subs = append(subs, subtaskState{
					engineer: strings.EqualFold(st.Fields.IssueType.Name, EngineerSubtaskType),
					qa:       isQASubtaskType(st.Fields.IssueType.Name),
					done:     isDoneStatus(st.Fields.Status.Name, st.Fields.Status.StatusCategory.Key),
				})
			}
			cand, ok := classifyStory(raw.Fields.Status.Name, subs, f)
			if !ok {
				continue
			}
			cand.Key = raw.Key
			cand.Summary = raw.Fields.Summary
			cand.Project = raw.Fields.Project.Key
			cand.URL = fmt.Sprintf("%s/browse/%s", c.baseURL, raw.Key)
			candidates = append(candidates, cand)
		}
		if page.IsLast || page.NextPageToken == "" {
			break
		}
		pageToken = page.NextPageToken
	}
	return candidates, nil
}

type subtaskState struct {
	engineer bool
	qa       bool
	done     bool
}

// classifyStory decides which status a Story should move to, based on its
// current status and sub-tasks. ok=false means leave the Story alone.
func classifyStory(status string, subs []subtaskState, f StoryFilter) (StoryCandidate, bool) {
	total, engineer, qa := len(subs), 0, 0
	allDone, engineerDone := true, true
	for _, st := range subs {
		if st.engineer {
			engineer++
			engineerDone = engineerDone && st.done
		}
		if st.qa {
			qa++
		}
		allDone = allDone && st.done
	}
	cand := StoryCandidate{Status: status, TotalSubtasks: total, EngineerSubtasks: engineer, QASubtasks: qa}

	switch {
	// Done requires QA to have tested the Story: at least one Sub-task QA must
	// exist, and (with every other sub-task) be Done. Without one, a Story that
	// is already Ready to Test stays put; otherwise rule 2 may still apply.
	case total > 0 && allDone && qa > 0:
		if strings.EqualFold(status, f.DoneStatus) {
			return cand, false
		}
		cand.Target = f.DoneStatus
		cand.Reason = fmt.Sprintf("semua %d sub-task Done (termasuk %d Sub-task QA)", total, qa)
		return cand, true

	case engineer > 0 && engineerDone:
		if containsFold(f.SkipStatuses, status) || strings.EqualFold(status, f.ReadyStatus) {
			return cand, false
		}
		cand.Target = f.ReadyStatus
		cand.Reason = fmt.Sprintf("semua %d %s Done", engineer, EngineerSubtaskType)
		return cand, true
	}
	return cand, false
}

func containsFold(list []string, v string) bool {
	for _, x := range list {
		if strings.EqualFold(x, v) {
			return true
		}
	}
	return false
}

// searchStories fetches one page of Stories (with their subtasks) for the JQL.
func (c *Client) searchStories(jql, pageToken string) (*storySearchResponse, error) {
	body := map[string]interface{}{
		"jql":        jql,
		"maxResults": 100,
		"fields":     []string{"summary", "status", "project", "subtasks"},
	}
	if pageToken != "" {
		body["nextPageToken"] = pageToken
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	resp, err := c.do(http.MethodPost, "/rest/api/3/search/jql", payload)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var result storySearchResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return &result, nil
}

// TransitionIssue moves an issue to the status named targetStatus, using whichever
// workflow transition leads there. Returns an error if no such transition exists.
func (c *Client) TransitionIssue(issueKey, targetStatus string) error {
	resp, err := c.do(http.MethodGet, fmt.Sprintf("/rest/api/3/issue/%s/transitions", issueKey), nil)
	if err != nil {
		return err
	}
	var result struct {
		Transitions []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			To   struct {
				Name string `json:"name"`
			} `json:"to"`
		} `json:"transitions"`
	}
	err = json.NewDecoder(resp.Body).Decode(&result)
	resp.Body.Close()
	if err != nil {
		return fmt.Errorf("decode transitions: %w", err)
	}

	transitionID := ""
	available := make([]string, 0, len(result.Transitions))
	for _, t := range result.Transitions {
		available = append(available, t.To.Name)
		if strings.EqualFold(t.To.Name, targetStatus) || strings.EqualFold(t.Name, targetStatus) {
			transitionID = t.ID
			break
		}
	}
	if transitionID == "" {
		return fmt.Errorf("no transition to %q (available: %s)", targetStatus, strings.Join(available, ", "))
	}

	payload, _ := json.Marshal(map[string]interface{}{
		"transition": map[string]string{"id": transitionID},
	})
	resp, err = c.do(http.MethodPost, fmt.Sprintf("/rest/api/3/issue/%s/transitions", issueKey), payload)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// do performs an authenticated Jira request and returns the response when the
// status is 2xx. The caller must close the response body.
func (c *Client) do(method, path string, payload []byte) (*http.Response, error) {
	var reqBody io.Reader
	if payload != nil {
		reqBody = bytes.NewReader(payload)
	}
	req, err := http.NewRequest(method, c.baseURL+path, reqBody)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.SetBasicAuth(c.email, c.apiToken)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("jira API %s %s returned %d: %s", method, path, resp.StatusCode, string(body))
	}
	return resp, nil
}

// isDoneStatus reports whether a sub-task status counts as finished.
func isDoneStatus(name, categoryKey string) bool {
	return strings.EqualFold(categoryKey, "done") || strings.EqualFold(name, "done")
}

// quoteJQLList renders values as a quoted, comma-separated JQL list.
func quoteJQLList(values []string) string {
	quoted := make([]string, 0, len(values))
	for _, v := range values {
		quoted = append(quoted, fmt.Sprintf(`"%s"`, strings.ReplaceAll(v, `"`, `\"`)))
	}
	return strings.Join(quoted, ",")
}

// nextDay converts YYYY-MM-DD into the following day as YYYY/MM/DD.
func nextDay(date string) string {
	t, err := time.Parse("2006-01-02", date)
	if err != nil {
		return strings.ReplaceAll(date, "-", "/")
	}
	return t.AddDate(0, 0, 1).Format("2006/01/02")
}
