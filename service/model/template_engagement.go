package model

import "context"

type TemplateEngagement struct {
	Likes     int64 `json:"explicit_like_count"`
	Favorites int64 `json:"favorite_count"`
	Liked     bool  `json:"explicit_liked"`
}

// TemplateEngagement keeps the new explicit actions separate from the legacy
// rows. The existing favorites UI treats both old sources as favorites.
func (m *TemplateModel) TemplateEngagement(ctx context.Context, actor, template int64) (TemplateEngagement, error) {
	var result TemplateEngagement
	err := m.DB.QueryRowContext(ctx, `
SELECT
  (SELECT COUNT(*) FROM template_explicit_likes WHERE template_id = ?),
  (SELECT COUNT(*) FROM (
    SELECT user_id FROM user_favorites WHERE target_type = 'template' AND target_id = ?
    UNION
    SELECT user_id FROM template_likes WHERE template_id = ?
  ) saved_by),
  EXISTS (SELECT 1 FROM template_explicit_likes WHERE template_id = ? AND user_id = ?)
`, template, template, template, template, actor).Scan(&result.Likes, &result.Favorites, &result.Liked)
	return result, err
}

func (m *TemplateModel) SetTemplateExplicitLike(ctx context.Context, actor, template int64, liked bool) error {
	if liked {
		_, err := m.DB.ExecContext(ctx, `INSERT INTO template_explicit_likes (template_id, user_id) VALUES (?, ?) ON DUPLICATE KEY UPDATE user_id = user_id`, template, actor)
		return err
	}
	_, err := m.DB.ExecContext(ctx, `DELETE FROM template_explicit_likes WHERE template_id = ? AND user_id = ?`, template, actor)
	return err
}
