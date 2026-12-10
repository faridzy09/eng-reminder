package notifier

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lionparcel/eng-reminder/internal/jira"
)

func TestSendLeadTaskReminderRespectsDiscordLimits(t *testing.T) {
	var msgs []discordPayload
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p discordPayload
		json.NewDecoder(r.Body).Decode(&p)
		msgs = append(msgs, p)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	// 11 small Epics (hits the embed-count limit) + 4 huge ones (hits the length limit).
	var epics []jira.LeadTaskEpic
	for i := 0; i < 15; i++ {
		e := jira.LeadTaskEpic{Key: fmt.Sprintf("E-%d", i), Summary: "epic", URL: "https://x/browse/E"}
		n := 1
		if i >= 11 {
			n = 60
		}
		for j := 0; j < n; j++ {
			e.Subtasks = append(e.Subtasks, jira.IncompleteSubtask{
				Key: fmt.Sprintf("T-%d", j), Summary: strings.Repeat("a", 100), URL: "https://x/browse/T",
				Missing: []string{"Assignee", "Expected Start Date", "Expected End Date"},
			})
		}
		epics = append(epics, e)
	}
	if err := NewDiscord(srv.URL).SendLeadTaskReminder(epics, []string{"123"}); err != nil {
		t.Fatal(err)
	}

	embeds := 0
	for i, m := range msgs {
		size := 0
		for _, e := range m.Embeds {
			size += len(e.Title) + len(e.Description) + len(e.Footer.Text)
		}
		if len(m.Embeds) > 10 || size > 6000 {
			t.Errorf("message %d exceeds Discord limits: %d embeds, %d chars", i, len(m.Embeds), size)
		}
		if mentioned := strings.Contains(m.Content, "<@123>"); mentioned != (i == 0) {
			t.Errorf("message %d: mentioned = %v", i, mentioned)
		}
		embeds += len(m.Embeds)
	}
	if embeds != len(epics) {
		t.Errorf("sent %d embeds, want %d", embeds, len(epics))
	}
	if !strings.Contains(msgs[0].Content, "Tugas Lead Cuy !!") {
		t.Errorf("missing title: %q", msgs[0].Content)
	}
}
