package notifier

import (
	"fmt"
	"strings"
	"time"

	"github.com/lionparcel/eng-reminder/internal/jira"
)

// SendLeadTaskReminder lists Ready to Develop Epics whose engineer sub-tasks still
// miss an assignee or expected dates, one embed per Epic.
func (d *Discord) SendLeadTaskReminder(epics []jira.LeadTaskEpic, mentionIDs []string) error {
	const (
		maxDescLen       = 2000 // per Epic, keeps one huge Epic from flooding the channel
		maxMessageLen    = 5500 // Discord caps all embeds of one message at 6000 chars
		maxEmbedsPerSend = 10
	)

	total := 0
	for _, e := range epics {
		total += len(e.Subtasks)
	}
	header := fmt.Sprintf(
		"🚨 **Tugas Lead Cuy !!** %s\nAda **%d** epic **Ready to Develop** dengan **%d** Sub-task Engineer yang belum lengkap. Tolong isi assignee, expected start date & expected end date ya.",
		buildMentionText(mentionIDs), len(epics), total,
	)

	var batch []discordEmbed
	batchLen := 0
	flush := func() error {
		err := d.send(discordPayload{Content: header, Embeds: batch})
		header, batch, batchLen = "", nil, 0 // mention leads only on the first message
		return err
	}

	for _, e := range epics {
		var sb strings.Builder
		for i, st := range e.Subtasks {
			line := fmt.Sprintf("🔸 [[%s] %s](%s)\n　❌ %s\n", st.Key, truncate(st.Summary, 80), st.URL, strings.Join(st.Missing, " · "))
			if sb.Len()+len(line) > maxDescLen {
				fmt.Fprintf(&sb, "_…dan %d sub-task lainnya_", len(e.Subtasks)-i)
				break
			}
			sb.WriteString(line)
		}
		embed := discordEmbed{
			Title:       fmt.Sprintf("📌 [%s] %s (%d sub-task)", e.Key, truncate(e.Summary, 150), len(e.Subtasks)),
			URL:         e.URL,
			Color:       colorOrange,
			Description: sb.String(),
			Footer:      &discordEmbedFooter{Text: "Eng Reminder • Tugas Lead"},
		}
		size := len(embed.Title) + len(embed.Description) + len(embed.Footer.Text)
		if len(batch) > 0 && (len(batch) == maxEmbedsPerSend || batchLen+size > maxMessageLen) {
			if err := flush(); err != nil {
				return err
			}
			time.Sleep(500 * time.Millisecond) // webhook rate limit: 5 requests / 2s
		}
		batch = append(batch, embed)
		batchLen += size
	}
	if len(batch) == 0 {
		return nil
	}
	return flush()
}
