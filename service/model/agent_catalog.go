package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	ErrAgentCatalogInvalid  = errors.New("invalid agent model configuration")
	ErrAgentCatalogConflict = errors.New("agent model identity conflict")
	ErrAgentCatalogNotFound = errors.New("agent model not found")
)

type AgentCatalogModel struct{ DB *sql.DB }

func NewAgentCatalogModel(db *sql.DB) *AgentCatalogModel { return &AgentCatalogModel{DB: db} }

const agentCatalogColumns = `id,model_code,display_name,provider_code,api_config_id,model_id,
	COALESCE(capability_json,'[]'),is_enabled,is_default,sort_order,input_price_per_million,
	cached_input_price_per_million,output_price_per_million,currency,created_at,updated_at,COALESCE(reasoning_efforts_json,''),reasoning_effort`

var agentCatalogCode = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

func scanAgentCatalog(row aiAPIConfigScanner) (*AgentModelCatalog, error) {
	c := &AgentModelCatalog{}
	err := row.Scan(&c.ID, &c.ModelCode, &c.DisplayName, &c.ProviderCode, &c.APIConfigID, &c.ModelID,
		&c.CapabilityJSON, &c.IsEnabled, &c.IsDefault, &c.SortOrder, &c.InputPricePerMillion,
		&c.CachedInputPricePerMillion, &c.OutputPricePerMillion, &c.Currency, &c.CreatedAt, &c.UpdatedAt, &c.ReasoningEffortsJSON, &c.ReasoningEffort)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAgentCatalogNotFound
	}
	return c, err
}

func (m *AgentCatalogModel) List(ctx context.Context, enabledOnly bool) ([]AgentModelCatalog, error) {
	if m == nil || m.DB == nil {
		return nil, ErrAgentCatalogInvalid
	}
	query := "SELECT " + agentCatalogColumns + " FROM agent_model_catalog"
	if enabledOnly {
		query += " WHERE is_enabled=1"
	}
	rows, err := m.DB.QueryContext(ctx, query+" ORDER BY sort_order,id LIMIT 101")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]AgentModelCatalog, 0)
	for rows.Next() {
		c, err := scanAgentCatalog(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, *c)
	}
	if len(items) > 100 {
		return nil, ErrAgentCatalogInvalid
	}
	return items, rows.Err()
}

func (m *AgentCatalogModel) Get(ctx context.Context, code string) (*AgentModelCatalog, error) {
	if m == nil || m.DB == nil || !agentCatalogCode.MatchString(code) {
		return nil, ErrAgentCatalogNotFound
	}
	c, err := scanAgentCatalog(m.DB.QueryRowContext(ctx, "SELECT "+agentCatalogColumns+" FROM agent_model_catalog WHERE model_code=?", code))
	if err == nil && c.ModelCode != code {
		return nil, ErrAgentCatalogNotFound
	}
	return c, err
}

func validAgentCatalogText(value string, maxRunes int) bool {
	if !utf8.ValidString(value) || strings.TrimSpace(value) != value || value == "" || utf8.RuneCountInString(value) > maxRunes {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validateAgentCatalog(c *AgentModelCatalog) error {
	if c == nil || c.ID < 0 || !agentCatalogCode.MatchString(c.ModelCode) || !agentProviderCode.MatchString(c.ProviderCode) ||
		!validAgentCatalogText(c.DisplayName, 64) || !validAgentCatalogText(c.ModelID, 128) || c.Currency != "USD" ||
		(c.APIConfigID != nil && *c.APIConfigID <= 0) || (c.IsDefault && !c.IsEnabled) || c.SortOrder < -(1<<31) || c.SortOrder > (1<<31)-1 || len(c.CapabilityJSON) > 4096 {
		return ErrAgentCatalogInvalid
	}
	var capabilities []string
	if err := json.Unmarshal([]byte(c.CapabilityJSON), &capabilities); err != nil || len(capabilities) == 0 || len(capabilities) > 16 {
		return ErrAgentCatalogInvalid
	}
	return nil
}

// Save upserts a stable model_code. A single database-scoped advisory lock
// serializes default selection, including an initially empty catalog. No
// provider credential is copied into the catalog or returned by Get/List.
func (m *AgentCatalogModel) Save(ctx context.Context, c *AgentModelCatalog) error {
	return m.save(ctx, c, nil)
}

func (m *AgentCatalogModel) SetHome(ctx context.Context, original AgentModelCatalog, effort string) error {
	return m.save(ctx, &original, &effort)
}

func (m *AgentCatalogModel) save(ctx context.Context, c *AgentModelCatalog, home *string) error {
	if m == nil || m.DB == nil {
		return ErrAgentCatalogInvalid
	}
	if err := validateAgentCatalog(c); err != nil {
		return err
	}
	conn, err := m.DB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var database string
	if err := conn.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&database); err != nil {
		return err
	}
	if database == "" {
		return ErrAgentCatalogInvalid
	}
	digest := sha256.Sum256([]byte(database))
	lockName := fmt.Sprintf("jdlg:agent-catalog:%x", digest[:16])
	var locked sql.NullInt64
	if err := conn.QueryRowContext(ctx, "SELECT GET_LOCK(?,10)", lockName).Scan(&locked); err != nil {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		return err
	}
	if !locked.Valid || locked.Int64 != 1 {
		return ErrAgentCatalogConflict
	}
	defer releaseAgentCatalogLock(conn, lockName)
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	query := "SELECT " + agentProviderColumns + " FROM ai_api_config WHERE task_type='ai_agent' AND provider_code=?"
	args := []any{c.ProviderCode}
	if c.APIConfigID != nil {
		query += " AND id=?"
		args = append(args, *c.APIConfigID)
	}
	provider, err := scanAIAPIConfig(tx.QueryRowContext(ctx, query+" FOR SHARE", args...))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAgentCatalogInvalid
	}
	if err != nil {
		return err
	}
	if provider.TaskType != "ai_agent" || provider.ProviderCode != c.ProviderCode || provider.ProtocolType != "openai_responses" ||
		!agentProviderSecretRef.MatchString(provider.APIKey) || (c.IsEnabled && !provider.IsActive) {
		return ErrAgentCatalogInvalid
	}
	existing, err := scanAgentCatalog(tx.QueryRowContext(ctx, "SELECT "+agentCatalogColumns+" FROM agent_model_catalog WHERE model_code=? FOR UPDATE", c.ModelCode))
	if err != nil && !errors.Is(err, ErrAgentCatalogNotFound) {
		return err
	}
	isNew := errors.Is(err, ErrAgentCatalogNotFound)
	if isNew && c.ID != 0 {
		return ErrAgentCatalogConflict
	}
	if !isNew && (existing.ModelCode != c.ModelCode || (c.ID != 0 && c.ID != existing.ID)) {
		return ErrAgentCatalogConflict
	}
	if isNew {
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM agent_model_catalog").Scan(&count); err != nil {
			return err
		}
		if count >= 100 {
			return ErrAgentCatalogInvalid
		}
	}
	if home != nil {
		// Serialize with catalog writers, then compare the model we validated. Never
		// write back a stale provider, model, price or capability after editing the home policy.
		if isNew || !existing.IsEnabled || !provider.IsActive || !reflect.DeepEqual(existing, c) {
			return ErrAgentCatalogConflict
		}
		if _, err = tx.ExecContext(ctx, "UPDATE agent_model_catalog SET is_default=0 WHERE is_default=1 AND model_code<>?", c.ModelCode); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE agent_model_catalog SET is_default=1, reasoning_effort=? WHERE model_code=?", *home, c.ModelCode); err != nil {
			return err
		}
		return tx.Commit()
	}
	if c.IsDefault {
		if _, err := tx.ExecContext(ctx, "UPDATE agent_model_catalog SET is_default=0 WHERE is_default=1 AND model_code<>?", c.ModelCode); err != nil {
			return err
		}
	}
	if !isNew {
		sameBinding := c.ModelID == existing.ModelID && c.ProviderCode == existing.ProviderCode && reflect.DeepEqual(c.APIConfigID, existing.APIConfigID)
		if sameBinding && c.ReasoningEffortsJSON == "" {
			c.ReasoningEffortsJSON = existing.ReasoningEffortsJSON
		}
		if sameBinding && c.ReasoningEffortsJSON == existing.ReasoningEffortsJSON {
			c.ReasoningEffort = existing.ReasoningEffort
		} else {
			c.ReasoningEffort = ""
		}
	}
	values := []any{c.DisplayName, c.ProviderCode, c.APIConfigID, c.ModelID, c.CapabilityJSON, c.IsEnabled, c.IsDefault, c.SortOrder,
		c.InputPricePerMillion, c.CachedInputPricePerMillion, c.OutputPricePerMillion, c.Currency, c.ReasoningEffortsJSON, c.ReasoningEffort, c.ModelCode}
	if isNew {
		_, err = tx.ExecContext(ctx, `INSERT INTO agent_model_catalog
			(display_name,provider_code,api_config_id,model_id,capability_json,is_enabled,is_default,sort_order,
			input_price_per_million,cached_input_price_per_million,output_price_per_million,currency,reasoning_efforts_json,reasoning_effort,model_code)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, values...)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE agent_model_catalog SET display_name=?,provider_code=?,api_config_id=?,model_id=?,capability_json=?,
			is_enabled=?,is_default=?,sort_order=?,input_price_per_million=?,cached_input_price_per_million=?,output_price_per_million=?,currency=?,reasoning_efforts_json=?,reasoning_effort=?
			WHERE model_code=?`, values...)
	}
	if err != nil {
		return err
	}
	saved, err := scanAgentCatalog(tx.QueryRowContext(ctx, "SELECT "+agentCatalogColumns+" FROM agent_model_catalog WHERE model_code=?", c.ModelCode))
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	*c = *saved
	return nil
}

func releaseAgentCatalogLock(conn *sql.Conn, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var released sql.NullInt64
	if err := conn.QueryRowContext(ctx, "SELECT RELEASE_LOCK(?)", name).Scan(&released); err != nil || !released.Valid || released.Int64 != 1 {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	}
}
