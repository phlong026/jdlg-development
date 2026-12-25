package model

// InitBudgetTable 只建空表。草稿及发布版本都追加快照，便于咨询按当时的版本核价。
func (m *TemplateModel) InitBudgetTable() error {
	_, err := m.DB.Exec(`CREATE TABLE IF NOT EXISTS template_budget_revisions (
  revision BIGINT UNSIGNED NOT NULL PRIMARY KEY COMMENT '乐观锁，每次保存、发布和回退递增',
  version BIGINT UNSIGNED NULL UNIQUE COMMENT '发布版本，草稿为 NULL',
  action VARCHAR(16) NOT NULL COMMENT 'save / publish / rollback',
  source_version BIGINT UNSIGNED NULL COMMENT '回退来源版本',
  operator_id BIGINT UNSIGNED NOT NULL COMMENT '后台操作人',
  config JSON NOT NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
 ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='模板广场建房预算快照'`)
	return err
}
