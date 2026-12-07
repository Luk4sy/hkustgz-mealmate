package runs

import "context"

type ConversationSummary struct {
	ID        string  `json:"id"`
	Title     string  `json:"title"`
	LatestRun *string `json:"latest_run_id"`
	Status    *string `json:"latest_run_status"`
}

const catalogConversationProjection = `
SELECT c.id,
 COALESCE((SELECT substr(i.text,1,64) FROM v2_run r JOIN v2_input i ON i.run_id=r.id
   WHERE r.conversation=c.id AND i.seq=1 ORDER BY r.rowid LIMIT 1),''),
 l.id,l.status
FROM v2_conversation c LEFT JOIN v2_run l ON l.id=(
 SELECT id FROM v2_run WHERE conversation=c.id ORDER BY rowid DESC LIMIT 1
)`

func scanConversationSummary(row interface{ Scan(...any) error }) (ConversationSummary, error) {
	var summary ConversationSummary
	err := row.Scan(&summary.ID, &summary.Title, &summary.LatestRun, &summary.Status)
	return summary, err
}

func (m *Manager) ConversationSummaries(ctx context.Context, owner string) ([]ConversationSummary, error) {
	rows, err := m.db.QueryContext(ctx, catalogConversationProjection+" WHERE c.owner=? ORDER BY c.rowid DESC", owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	summaries := []ConversationSummary{}
	for rows.Next() {
		summary, err := scanConversationSummary(rows)
		if err != nil {
			return nil, err
		}
		summaries = append(summaries, summary)
	}
	return summaries, rows.Err()
}

func (m *Manager) ConversationSummary(ctx context.Context, owner, id string) (ConversationSummary, error) {
	return scanConversationSummary(m.db.QueryRowContext(ctx, catalogConversationProjection+" WHERE c.owner=? AND c.id=?", owner, id))
}
