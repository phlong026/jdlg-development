package model

import (
	"context"
	"strings"
)

// PublishedByIDs revalidates all selected template references in one query.
// Only public fields enter the assistant, never the legacy prompt suffix.
func (m *TemplateModel) PublishedByIDs(ctx context.Context, ids []int64) ([]*Template, error) {
	if m == nil || m.DB == nil || len(ids) == 0 || len(ids) > 8 {
		return nil, ErrAgentRunInvalid
	}
	args := []any{LegacyTemplatePromptPrefix}
	for _, id := range ids {
		if id <= 0 {
			return nil, ErrAgentRunInvalid
		}
		args = append(args, id)
	}
	placeholders := strings.Repeat("?,", len(ids)-1) + "?"
	rows, err := m.DB.QueryContext(ctx, `SELECT id,name,category,SUBSTRING_INDEX(COALESCE(description,''),?,1),status,publish_scope
        FROM templates WHERE status='published' AND publish_scope='square' AND id IN (`+placeholders+`) LIMIT 8`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Template
	for rows.Next() {
		item := &Template{}
		if err := rows.Scan(&item.ID, &item.Name, &item.Category, &item.Description, &item.Status, &item.PublishScope); err != nil {
			return nil, err
		}
		normalizeTemplateRecord(item)
		out = append(out, item)
	}
	return out, rows.Err()
}
