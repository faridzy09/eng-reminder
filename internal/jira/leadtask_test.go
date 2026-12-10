package jira

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestGetLeadTasks(t *testing.T) {
	var epicJQL, subtaskJQL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rest/api/3/field" {
			// "Expected Start Date" exists twice, as with team-managed projects.
			w.Write([]byte(`[{"id":"cf_1","name":"Expected Start Date"},{"id":"cf_1b","name":"Expected Start Date"},{"id":"cf_2","name":"Expected end date"},{"id":"x","name":"Other"}]`))
			return
		}
		var req struct {
			JQL           string `json:"jql"`
			NextPageToken string `json:"nextPageToken"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		switch {
		case strings.Contains(req.JQL, "issuetype = Epic") && req.NextPageToken == "":
			epicJQL = req.JQL
			w.Write([]byte(`{"issues":[{"key":"E-1","fields":{"summary":"Epic satu"}}],"nextPageToken":"p2"}`))
		case strings.Contains(req.JQL, "issuetype = Epic"):
			w.Write([]byte(`{"issues":[{"key":"E-2","fields":{"summary":"Epic lengkap"}}]}`))
		case strings.Contains(req.JQL, "Sub-task Engineer"):
			subtaskJQL = req.JQL
			w.Write([]byte(`{"issues":[
				{"key":"T-1","fields":{"summary":"kosong semua","parent":{"key":"S-1"},"assignee":null,"cf_1":null,"cf_2":null}},
				{"key":"T-2","fields":{"summary":"tanpa end","parent":{"key":"S-1"},"assignee":{"displayName":"A"},"cf_1":null,"cf_1b":"2026-12-10","cf_2":null}},
				{"key":"T-3","fields":{"summary":"lengkap","parent":{"key":"S-2"},"assignee":{"displayName":"A"},"cf_1":"2026-12-10","cf_2":"2026-12-11"}}]}`))
		default:
			w.Write([]byte(`{"issues":[{"key":"S-1","fields":{"parent":{"key":"E-1"}}},{"key":"S-2","fields":{"parent":{"key":"E-2"}}}]}`))
		}
	}))
	defer srv.Close()

	got, err := NewClient(srv.URL, "", "").GetLeadTasks()
	if err != nil {
		t.Fatal(err)
	}
	want := []LeadTaskEpic{{Key: "E-1", Summary: "Epic satu", URL: srv.URL + "/browse/E-1", Subtasks: []IncompleteSubtask{
		{Key: "T-1", Summary: "kosong semua", URL: srv.URL + "/browse/T-1", Missing: []string{"Assignee", "Expected Start Date", "Expected End Date"}},
		{Key: "T-2", Summary: "tanpa end", URL: srv.URL + "/browse/T-2", Missing: []string{"Expected End Date"}},
	}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if !strings.Contains(epicJQL, `project in ("GENESIS","CUST","WEBLP","CORB")`) {
		t.Errorf("epic JQL is not limited to the lead projects: %s", epicJQL)
	}
	for _, k := range []string{"E-1", "E-2", "S-1", "S-2"} {
		if !strings.Contains(subtaskJQL, `"`+k+`"`) {
			t.Errorf("sub-task JQL misses parent %s: %s", k, subtaskJQL)
		}
	}
}
