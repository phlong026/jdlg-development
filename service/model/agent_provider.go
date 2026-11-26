package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

var ErrAgentProviderInvalid = errors.New("invalid agent provider configuration")

var agentProviderCode = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
var agentProviderSecretRef = regexp.MustCompile(`^env:AGENT_PROVIDER_KEY_[A-Z0-9_]{1,64}$`)

// AgentProviderModel reuses the connection table, without the legacy ai_chat
// single-active-provider cache or fallback. api_key contains a reference only;
// the actual credential is supplied by the deployment's secret environment.
type AgentProviderModel struct{ DB *sql.DB }

func NewAgentProviderModel(db *sql.DB) *AgentProviderModel { return &AgentProviderModel{DB: db} }

const agentProviderColumns = `id, task_type, provider_code, provider_name, protocol_type, is_active, api_endpoint, method, api_key, api_key_location, api_key_name, headers, body_template, prompt_path, enable_prompt_optimization, image_path, created_at, updated_at`

func (m *AgentProviderModel) Get(ctx context.Context, id *int64, code string) (*AIAPIConfig, error) {
	if m == nil || m.DB == nil || !agentProviderCode.MatchString(code) || (id != nil && *id <= 0) {
		return nil, ErrAgentProviderInvalid
	}
	query := `SELECT ` + agentProviderColumns + ` FROM ai_api_config WHERE task_type='ai_agent' AND provider_code=?`
	args := []any{code}
	if id != nil {
		query += ` AND id=?`
		args = append(args, *id)
	}
	return scanAIAPIConfig(m.DB.QueryRowContext(ctx, query, args...))
}

func (m *AgentProviderModel) List(ctx context.Context) ([]AIAPIConfig, error) {
	if m == nil || m.DB == nil {
		return nil, ErrAgentProviderInvalid
	}
	rows, err := m.DB.QueryContext(ctx, `SELECT `+agentProviderColumns+` FROM ai_api_config WHERE task_type='ai_agent' ORDER BY id LIMIT 101`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]AIAPIConfig, 0)
	for rows.Next() {
		item, scanErr := scanAIAPIConfig(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, *item)
	}
	if len(items) > 100 {
		return nil, ErrAgentProviderInvalid
	}
	return items, rows.Err()
}

func (m *AgentProviderModel) Save(ctx context.Context, cfg *AIAPIConfig) error {
	if m == nil || m.DB == nil || cfg == nil || cfg.ID < 0 || cfg.TaskType != "ai_agent" || cfg.ProtocolType != "openai_responses" || cfg.Method != "POST" || !agentProviderCode.MatchString(cfg.ProviderCode) || !agentProviderSecretRef.MatchString(cfg.APIKey) || cfg.APIKeyLocation != "header_bearer" || cfg.APIKeyName != "Authorization" || len(cfg.APIEndpoint) > 512 || utf8.RuneCountInString(cfg.ProviderName) > 64 || strings.TrimSpace(cfg.ProviderName) == "" || len(cfg.Headers) > 2048 || cfg.BodyTemplate != "" {
		return ErrAgentProviderInvalid
	}
	// Serialize provider admission even when there are no rows to lock yet.
	// This also guarantees the bounded admin list remains readable after saves.
	conn, err := m.DB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var database string
	if err = conn.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&database); err != nil {
		return err
	}
	digest := sha256.Sum256([]byte(database))
	lockName := fmt.Sprintf("jdlg:agent-providers:%x", digest[:16])
	var acquired sql.NullInt64
	if err = conn.QueryRowContext(ctx, "SELECT GET_LOCK(?,10)", lockName).Scan(&acquired); err != nil {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		return err
	}
	if !acquired.Valid || acquired.Int64 != 1 {
		return ErrAgentProviderInvalid
	}
	defer releaseAgentCatalogLock(conn, lockName)
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if cfg.ID > 0 {
		var taskType, providerCode string
		if err = tx.QueryRowContext(ctx, `SELECT task_type,provider_code FROM ai_api_config WHERE id=? FOR UPDATE`, cfg.ID).Scan(&taskType, &providerCode); err != nil {
			return err
		}
		// The stable provider identity is also the credential reference boundary.
		if taskType != "ai_agent" || providerCode != cfg.ProviderCode {
			return ErrAgentProviderInvalid
		}
		_, err = tx.ExecContext(ctx, `UPDATE ai_api_config SET provider_name=?,protocol_type='openai_responses',is_active=?,api_endpoint=?,method='POST',api_key=?,api_key_location='header_bearer',api_key_name='Authorization',headers=?,updated_at=NOW() WHERE id=? AND task_type='ai_agent'`, cfg.ProviderName, cfg.IsActive, cfg.APIEndpoint, cfg.APIKey, cfg.Headers, cfg.ID)
	} else {
		var count int
		if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM ai_api_config WHERE task_type='ai_agent'`).Scan(&count); err != nil {
			return err
		}
		if count >= 100 {
			return ErrAgentProviderInvalid
		}
		var result sql.Result
		result, err = tx.ExecContext(ctx, `INSERT INTO ai_api_config(task_type,provider_code,provider_name,protocol_type,is_active,api_endpoint,method,api_key,api_key_location,api_key_name,headers,body_template,enable_prompt_optimization) VALUES('ai_agent',?,?,'openai_responses',?,?,'POST',?,'header_bearer','Authorization',?,'',0)`, cfg.ProviderCode, cfg.ProviderName, cfg.IsActive, cfg.APIEndpoint, cfg.APIKey, cfg.Headers)
		if err == nil {
			cfg.ID, err = result.LastInsertId()
		}
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}
