package jira

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

const (
	readyToDevelopStatus = "Ready to Develop"
	expectedStartField   = "Expected Start Date"
	expectedEndField     = "Expected End Date"
)

// leadTaskProjects are the Jira project keys covered by the lead task reminder.
var leadTaskProjects = []string{"GENESIS", "CUST", "WEBLP", "CORB"}

// LeadTaskEpic is a Ready to Develop Epic that still has incomplete engineer sub-tasks.
type LeadTaskEpic struct {
	Key      string
	Summary  string
	URL      string
	Subtasks []IncompleteSubtask
}

// IncompleteSubtask is a Sub-task Engineer with at least one planning field empty.
type IncompleteSubtask struct {
	Key     string
	Summary string
	URL     string
	Missing []string // empty fields, e.g. "Assignee", "Expected Start Date"
}

type rawIssue struct {
	Key    string                     `json:"key"`
	Fields map[string]json.RawMessage `json:"fields"`
}

// GetLeadTasks returns every Ready to Develop Epic in leadTaskProjects having an unfinished Sub-task
// Engineer whose assignee, Expected Start Date, or Expected End Date is empty.
func (c *Client) GetLeadTasks() ([]LeadTaskEpic, error) {
	ids, err := c.fieldIDs(expectedStartField, expectedEndField)
	if err != nil {
		return nil, err
	}

	epics, err := c.searchAll(fmt.Sprintf(
		`project in (%s) AND issuetype = Epic AND status = "%s" ORDER BY created ASC`,
		quoteJQLList(leadTaskProjects), readyToDevelopStatus,
	), []string{"summary"})
	if err != nil {
		return nil, fmt.Errorf("search epics: %w", err)
	}

	// Hierarchy is Epic → Story/Task → Sub-task Engineer, so map every possible
	// sub-task parent back to its Epic.
	epicOf := make(map[string]string, len(epics))
	var parents []string
	for _, e := range epics {
		epicOf[e.Key] = e.Key
		parents = append(parents, e.Key)
	}
	children, err := c.searchByParent(parents, "", []string{"parent"})
	if err != nil {
		return nil, fmt.Errorf("search epic children: %w", err)
	}
	for _, ch := range children {
		epicOf[ch.Key] = epicOf[ch.parentKey()]
		parents = append(parents, ch.Key)
	}

	fields := []string{"summary", "parent", "assignee"}
	fields = append(fields, ids[expectedStartField]...)
	fields = append(fields, ids[expectedEndField]...)
	subtasks, err := c.searchByParent(parents, fmt.Sprintf(`issuetype = "%s" AND statusCategory != Done`, EngineerSubtaskType), fields)
	if err != nil {
		return nil, fmt.Errorf("search engineer sub-tasks: %w", err)
	}

	byEpic := make(map[string][]IncompleteSubtask)
	for _, st := range subtasks {
		var missing []string
		if st.allEmpty("assignee") {
			missing = append(missing, "Assignee")
		}
		for _, name := range []string{expectedStartField, expectedEndField} {
			if st.allEmpty(ids[name]...) {
				missing = append(missing, name)
			}
		}
		if len(missing) == 0 {
			continue
		}
		epic := epicOf[st.parentKey()]
		byEpic[epic] = append(byEpic[epic], IncompleteSubtask{
			Key: st.Key, Summary: st.summary(), URL: c.browseURL(st.Key), Missing: missing,
		})
	}

	var result []LeadTaskEpic
	for _, e := range epics {
		if subs := byEpic[e.Key]; len(subs) > 0 {
			result = append(result, LeadTaskEpic{Key: e.Key, Summary: e.summary(), URL: c.browseURL(e.Key), Subtasks: subs})
		}
	}
	return result, nil
}

// fieldIDs resolves Jira field names to IDs. One name may map to several IDs,
// because team-managed projects each define their own copy of a custom field.
func (c *Client) fieldIDs(names ...string) (map[string][]string, error) {
	resp, err := c.do(http.MethodGet, "/rest/api/3/field", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var all []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&all); err != nil {
		return nil, fmt.Errorf("decode fields: %w", err)
	}

	ids := make(map[string][]string, len(names))
	for _, name := range names {
		for _, f := range all {
			if strings.EqualFold(strings.TrimSpace(f.Name), name) {
				ids[name] = append(ids[name], f.ID)
			}
		}
		if len(ids[name]) == 0 {
			return nil, fmt.Errorf("jira field %q not found", name)
		}
	}
	return ids, nil
}

// searchByParent returns the children of the given issues, optionally narrowed by
// an extra JQL clause. Keys are sent in chunks to keep the JQL short.
func (c *Client) searchByParent(parents []string, extraJQL string, fields []string) ([]rawIssue, error) {
	const chunk = 100
	var out []rawIssue
	for i := 0; i < len(parents); i += chunk {
		end := i + chunk
		if end > len(parents) {
			end = len(parents)
		}
		jql := fmt.Sprintf("parent in (%s)", quoteJQLList(parents[i:end]))
		if extraJQL != "" {
			jql += " AND " + extraJQL
		}
		issues, err := c.searchAll(jql+" ORDER BY key ASC", fields)
		if err != nil {
			return nil, err
		}
		out = append(out, issues...)
	}
	return out, nil
}

// searchAll runs a JQL query and follows pagination to the last page.
func (c *Client) searchAll(jql string, fields []string) ([]rawIssue, error) {
	var out []rawIssue
	body := map[string]interface{}{"jql": jql, "maxResults": 100, "fields": fields}
	for {
		payload, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshal request: %w", err)
		}
		resp, err := c.do(http.MethodPost, "/rest/api/3/search/jql", payload)
		if err != nil {
			return nil, err
		}
		var page struct {
			Issues        []rawIssue `json:"issues"`
			NextPageToken string     `json:"nextPageToken"`
		}
		err = json.NewDecoder(resp.Body).Decode(&page)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("decode response: %w", err)
		}
		out = append(out, page.Issues...)
		if page.NextPageToken == "" {
			return out, nil
		}
		body["nextPageToken"] = page.NextPageToken
	}
}

func (c *Client) browseURL(key string) string {
	return fmt.Sprintf("%s/browse/%s", c.baseURL, key)
}

// allEmpty reports whether every given field is absent, null, or blank.
func (r rawIssue) allEmpty(fieldIDs ...string) bool {
	for _, id := range fieldIDs {
		switch string(r.Fields[id]) {
		case "", "null", `""`:
		default:
			return false
		}
	}
	return true
}

func (r rawIssue) summary() string {
	var s string
	_ = json.Unmarshal(r.Fields["summary"], &s)
	return s
}

func (r rawIssue) parentKey() string {
	var p struct {
		Key string `json:"key"`
	}
	_ = json.Unmarshal(r.Fields["parent"], &p)
	return p.Key
}
